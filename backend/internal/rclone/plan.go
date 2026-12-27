package rclone

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"octobucket/backend/internal/rpc"
)

type planLog struct {
	mode        Mode
	plan        Plan
	reportBytes int64
	lastErr     string
	parseErr    error
	// Only displayed items need individual sizes. Totals include every file.
	displayed   map[string]int
	writes      int
	destDeletes int
	moveDeletes map[string]bool
	matchedHash map[string]bool
}

func newPlanLog(mode Mode) *planLog {
	return &planLog{
		mode: mode, plan: Plan{Items: []PlanItem{}, Errors: []FileError{}},
		displayed: make(map[string]int), moveDeletes: make(map[string]bool),
		matchedHash: make(map[string]bool),
	}
}

func (p *planLog) addItem(op, path string, size int64) {
	if len(p.plan.Items) == MaxPlanItems {
		p.plan.Truncated = true
		return
	}
	p.displayed[path] = len(p.plan.Items)
	p.plan.Items = append(p.plan.Items, PlanItem{Op: op, Path: path, Size: size})
}

func (p *planLog) line(line []byte) {
	var l logLine
	if err := json.Unmarshal(line, &l); err != nil {
		p.parseErr = errors.New("invalid rclone JSON log")
		return
	}
	p.plan.Skipped.note(l)
	switch {
	case l.Level == "debug" && l.Object == "" && strings.HasPrefix(l.Msg, "Sync Logger: "):
		p.comparison(strings.TrimPrefix(l.Msg, "Sync Logger: "))
	case p.mode == ModeMove && l.Level == "debug" && l.Object != "" && verifiedDigest(l.Msg):
		if len(p.matchedHash) == MaxPlanItems {
			p.parseErr = errors.New("rclone comparison missed checksum records")
			return
		}
		p.matchedHash[l.Object] = true
	case l.Level == "error" || l.Level == "critical":
		p.lastErr = l.Msg
		if len(p.plan.Errors) < MaxErrors {
			p.plan.Errors = append(p.plan.Errors, FileError{Path: l.Object, Message: l.Msg})
		}
	case l.Object != "" && l.Skipped != "":
		p.skipped(l)
	}
}

// rclone logs "<hash> = <digest> OK" after comparing nonempty object
// digests. Size, mtime and the --checksum flag alone cannot prove equality.
func verifiedDigest(msg string) bool {
	sum, ok := strings.CutSuffix(msg, " OK")
	if !ok {
		return false
	}
	method, digest, ok := strings.Cut(sum, " = ")
	if !ok {
		return false
	}
	var n int
	switch method {
	case "md5":
		n = 16
	case "sha1":
		n = 20
	case "sha256":
		n = 32
	case "sha512":
		n = 64
	default:
		return false
	}
	if len(digest) != hex.EncodedLen(n) {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

func (p *planLog) comparison(msg string) {
	kind, record, ok := strings.Cut(msg, ": ")
	line, terminated := strings.CutSuffix(record, "\n")
	if !ok || !terminated || len(line) < 3 || line[1] != ' ' {
		p.parseErr = errors.New("unrecognized rclone comparison record")
		return
	}
	p.reportBytes += int64(len(record))
	path := line[2:]
	switch {
	case kind == "MissingOnDst" && line[0] == '+':
		p.plan.Add++
		p.addItem("add", path, 0)
	case kind == "Differ" && line[0] == '*':
		p.plan.Update++
		p.addItem("update", path, 0)
	case kind == "MissingOnSrc" && line[0] == '-':
		if p.mode == ModeSync {
			p.plan.Delete++
			p.addItem("delete", path, 0)
		}
	case kind == "Match" && line[0] == '=':
		p.plan.Same++
		if p.mode == ModeMove && !p.matchedHash[path] {
			p.plan.weakMatch = true
		}
	case kind == "Error" && line[0] == '!':
		// rclone also emits this after skipping a source deletion in a dry
		// move. Ignore only an explicit skipped deletion for the same path.
		if !p.moveDeletes[path] {
			p.parseErr = errors.New("rclone could not compare a file")
		}
		delete(p.moveDeletes, path)
	default:
		p.parseErr = errors.New("unrecognized rclone comparison action")
	}
	delete(p.matchedHash, path)
}

func (p *planLog) skipped(l logLine) {
	switch l.Skipped {
	case "remove directory":
		p.plan.DeleteDirs++
		p.addItem("deleteDir", l.Object, 0)
		return
	case "copy", "move", "delete":
	default:
		return
	}
	if l.Size == nil || *l.Size < 0 {
		p.parseErr = errors.New("missing file size in rclone dry run")
		return
	}
	if p.mode == ModeMove {
		p.plan.DeleteSource++
		if l.Skipped == "delete" {
			if len(p.moveDeletes) >= MaxPlanItems {
				p.parseErr = errors.New("rclone comparison missed source deletion records")
				return
			}
			p.moveDeletes[l.Object] = true
			p.addItem("deleteSource", l.Object, *l.Size)
			return
		}
	}
	if l.Skipped == "delete" {
		p.destDeletes++
	} else {
		p.writes++
		p.plan.Bytes += *l.Size
	}
	if index, ok := p.displayed[l.Object]; ok {
		p.plan.Items[index].Size = *l.Size
	}
}

func (p *planLog) finish(reportBytes int64) (Plan, error) {
	if p.parseErr != nil {
		return Plan{}, rpc.Errorf(rpc.KindInternal, "read rclone plan: %v", p.parseErr)
	}
	if p.lastErr != "" || len(p.plan.Errors) > 0 {
		return p.plan, rpc.Errorf(rpc.KindInternal, "rclone dry run failed: %s", p.lastErr)
	}
	if p.reportBytes != reportBytes || p.writes != p.plan.Add+p.plan.Update || p.destDeletes != p.plan.Delete ||
		(p.mode == ModeMove && p.plan.DeleteSource != p.writes+p.plan.Same) {
		return Plan{}, rpc.Errorf(rpc.KindInternal, "rclone returned an incomplete comparison report")
	}
	return p.plan, nil
}
