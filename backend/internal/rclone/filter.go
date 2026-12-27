package rclone

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// MaxFilterPatterns caps each pattern list of a job.
const MaxFilterPatterns = 100

// MaxGlobStars is the longest run of stars a pattern may hold: "*" stays
// within a name, "**" crosses folders, rclone gives more no meaning.
const MaxGlobStars = 2

// Filters selects the files of a job. Paths are relative to each side's root
// (bucket prefix or local folder). Exclusions win over inclusions; with any
// inclusion, files matching none of them are excluded. Zero sizes and ages
// mean "no limit".
type Filters struct {
	Include        []string `json:"include,omitempty"`
	Exclude        []string `json:"exclude,omitempty"`
	MinSizeBytes   int64    `json:"minSizeBytes,omitempty"`
	MaxSizeBytes   int64    `json:"maxSizeBytes,omitempty"`
	MinAgeSeconds  int64    `json:"minAgeSeconds,omitempty"`
	MaxAgeSeconds  int64    `json:"maxAgeSeconds,omitempty"`
	DeleteExcluded bool     `json:"deleteExcluded,omitempty"`
}

type FilterReason int

const (
	FilterBadPattern FilterReason = iota + 1
	FilterDirPattern
	FilterTooMany
	FilterSize
	FilterAge
)

type FilterError struct {
	Field   string
	Reason  FilterReason
	Pattern string
	Err     error
}

func (e *FilterError) Error() string {
	switch e.Reason {
	case FilterBadPattern:
		return fmt.Sprintf("invalid pattern %q: %v", e.Pattern, e.Err)
	case FilterDirPattern:
		return fmt.Sprintf("pattern %q names a folder; use %q", e.Pattern, e.Pattern+"**")
	case FilterTooMany:
		return fmt.Sprintf("at most %d patterns are allowed", MaxFilterPatterns)
	case FilterSize:
		return "file sizes must not be negative and the minimum must not exceed the maximum"
	case FilterAge:
		return "file ages must not be negative and the minimum must not exceed the maximum"
	}
	return "invalid filter"
}

func (f Filters) IsZero() bool { return f.Equal(Filters{}) }

func (f Filters) Equal(o Filters) bool {
	return slices.Equal(f.Include, o.Include) && slices.Equal(f.Exclude, o.Exclude) &&
		f.MinSizeBytes == o.MinSizeBytes && f.MaxSizeBytes == o.MaxSizeBytes &&
		f.MinAgeSeconds == o.MinAgeSeconds && f.MaxAgeSeconds == o.MaxAgeSeconds &&
		f.DeleteExcluded == o.DeleteExcluded
}

func (f Filters) Clone() Filters {
	f.Include = slices.Clone(f.Include)
	f.Exclude = slices.Clone(f.Exclude)
	return f
}

// Normalize trims the patterns and drops empty ones.
func (f *Filters) Normalize() {
	f.Include = normalizePatterns(f.Include)
	f.Exclude = normalizePatterns(f.Exclude)
}

func normalizePatterns(ps []string) []string {
	var out []string
	for _, p := range ps {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Validate returns a *FilterError for the first problem.
func (f Filters) Validate() error {
	for _, l := range []struct {
		field    string
		patterns []string
	}{{field: "filters.exclude", patterns: f.Exclude}, {field: "filters.include", patterns: f.Include}} {
		if len(l.patterns) > MaxFilterPatterns {
			return &FilterError{Field: l.field, Reason: FilterTooMany}
		}
		for _, p := range l.patterns {
			if err := checkPattern(p); err != nil {
				err.Field = l.field
				return err
			}
		}
	}
	if f.MinSizeBytes < 0 || f.MaxSizeBytes < 0 ||
		(f.MaxSizeBytes > 0 && f.MinSizeBytes > f.MaxSizeBytes) {
		field := "filters.minSizeBytes"
		if f.MaxSizeBytes < 0 {
			field = "filters.maxSizeBytes"
		}
		return &FilterError{Field: field, Reason: FilterSize}
	}
	if f.MinAgeSeconds < 0 || f.MaxAgeSeconds < 0 ||
		(f.MaxAgeSeconds > 0 && f.MinAgeSeconds > f.MaxAgeSeconds) {
		field := "filters.minAgeSeconds"
		if f.MaxAgeSeconds < 0 {
			field = "filters.maxAgeSeconds"
		}
		return &FilterError{Field: field, Reason: FilterAge}
	}
	return nil
}

func checkPattern(p string) *FilterError {
	switch {
	case p == "" || strings.ContainsAny(p, "\r\n"):
		return &FilterError{Reason: FilterBadPattern, Pattern: p,
			Err: fmt.Errorf("empty or multi-line")}
	case strings.HasSuffix(p, "/"):
		// rclone applies such rules to folders only, with its own pruning
		// rules; Matcher could not follow them exactly.
		return &FilterError{Reason: FilterDirPattern, Pattern: p}
	case strings.Contains(p, "{{"):
		// Regular expressions in globs need a newer rclone than we require.
		return &FilterError{Reason: FilterBadPattern, Pattern: p,
			Err: fmt.Errorf("regular expressions are not supported")}
	}
	if _, err := compileGlob(p); err != nil {
		return &FilterError{Reason: FilterBadPattern, Pattern: p, Err: err}
	}
	return nil
}

type rule struct {
	include bool
	pattern string
}

// rules lists the filter rules in rclone's first-match order.
func (f Filters) rules() []rule {
	rs := make([]rule, 0, len(f.Exclude)+len(f.Include)+1)
	for _, p := range f.Exclude {
		rs = append(rs, rule{pattern: p})
	}
	for _, p := range f.Include {
		rs = append(rs, rule{include: true, pattern: p})
	}
	if len(f.Include) > 0 {
		rs = append(rs, rule{pattern: "**"})
	}
	return rs
}

func (f Filters) args(mode Mode) []string {
	var a []string
	for _, r := range f.rules() {
		sign := "- "
		if r.include {
			sign = "+ "
		}
		a = append(a, "--filter", sign+r.pattern)
	}
	if f.MinSizeBytes > 0 {
		a = append(a, "--min-size", strconv.FormatInt(f.MinSizeBytes, 10)+"B")
	}
	if f.MaxSizeBytes > 0 {
		a = append(a, "--max-size", strconv.FormatInt(f.MaxSizeBytes, 10)+"B")
	}
	if f.MinAgeSeconds > 0 {
		a = append(a, "--min-age", strconv.FormatInt(f.MinAgeSeconds, 10)+"s")
	}
	if f.MaxAgeSeconds > 0 {
		a = append(a, "--max-age", strconv.FormatInt(f.MaxAgeSeconds, 10)+"s")
	}
	if f.DeleteExcluded && mode == ModeSync {
		a = append(a, "--delete-excluded")
	}
	return a
}

// MatchFunc reports whether a file at path (relative to a side's root) is
// selected.
type MatchFunc func(path string, size int64, modTime time.Time) bool

// Matcher returns the selection rclone makes with f at now. f must be valid.
func (f Filters) Matcher(now time.Time) (MatchFunc, error) {
	type compiled struct {
		include bool
		re      *regexp.Regexp
	}
	rs := f.rules()
	cs := make([]compiled, 0, len(rs))
	for _, r := range rs {
		re, err := compileGlob(r.pattern)
		if err != nil {
			return nil, err
		}
		cs = append(cs, compiled{include: r.include, re: re})
	}
	var newest, oldest time.Time
	if f.MinAgeSeconds > 0 {
		newest = now.Add(-time.Duration(f.MinAgeSeconds) * time.Second)
	}
	if f.MaxAgeSeconds > 0 {
		oldest = now.Add(-time.Duration(f.MaxAgeSeconds) * time.Second)
	}
	return func(path string, size int64, modTime time.Time) bool {
		switch {
		case f.MinSizeBytes > 0 && size < f.MinSizeBytes,
			f.MaxSizeBytes > 0 && size > f.MaxSizeBytes,
			!newest.IsZero() && modTime.After(newest),
			!oldest.IsZero() && modTime.Before(oldest):
			return false
		}
		for _, c := range cs {
			if c.re.MatchString(path) {
				return c.include
			}
		}
		return true
	}, nil
}

// compileGlob follows rclone's GlobPathToRegexp (fs/filter/glob.go, MIT):
// "*" stays within a path segment, "**" crosses them, a leading "/" anchors
// the pattern to the root and without it the pattern matches the end of the
// path at any depth.
func compileGlob(glob string) (*regexp.Regexp, error) {
	var re strings.Builder
	if rest, ok := strings.CutPrefix(glob, "/"); ok {
		glob = rest
		re.WriteByte('^')
	} else {
		re.WriteString("(^|/)")
	}
	stars := 0
	flushStars := func() error {
		switch {
		case stars > MaxGlobStars:
			return fmt.Errorf("more than %d stars in a row", MaxGlobStars)
		case stars == 1:
			re.WriteString(`[^/]*`)
		case stars == 2:
			re.WriteString(`.*`)
		}
		stars = 0
		return nil
	}
	var (
		inBraces  bool
		inBracket int
		escaped   bool
	)
	for _, c := range glob {
		if escaped {
			re.WriteRune(c)
			escaped = false
			continue
		}
		if c != '*' {
			if err := flushStars(); err != nil {
				return nil, err
			}
		}
		if inBracket > 0 {
			re.WriteRune(c)
			switch c {
			case '[':
				inBracket++
			case ']':
				inBracket--
			}
			continue
		}
		switch c {
		case '\\':
			re.WriteRune(c)
			escaped = true
		case '*':
			stars++
		case '?':
			re.WriteString(`[^/]`)
		case '[':
			re.WriteRune(c)
			inBracket++
		case ']':
			return nil, fmt.Errorf("mismatched ']'")
		case '{':
			if inBraces {
				return nil, fmt.Errorf("nested '{'")
			}
			inBraces = true
			re.WriteByte('(')
		case '}':
			if !inBraces {
				return nil, fmt.Errorf("mismatched '}'")
			}
			inBraces = false
			re.WriteByte(')')
		case ',':
			if inBraces {
				re.WriteByte('|')
			} else {
				re.WriteRune(c)
			}
		case '.', '+', '(', ')', '|', '^', '$':
			re.WriteByte('\\')
			re.WriteRune(c)
		default:
			re.WriteRune(c)
		}
	}
	if err := flushStars(); err != nil {
		return nil, err
	}
	switch {
	case escaped:
		return nil, fmt.Errorf("trailing '\\'")
	case inBracket > 0:
		return nil, fmt.Errorf("mismatched '['")
	case inBraces:
		return nil, fmt.Errorf("mismatched '{'")
	}
	re.WriteByte('$')
	return regexp.Compile(re.String())
}
