package mcp

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A question is asked of the person at the client (MCP elicitation), never
// answered by the model: no tool has a parameter that confirms.
//
// Clients cut long questions off: Claude Code shows three lines, each up to
// the width of the terminal. So lines are short, begin with what matters and
// come in the order of the fields.
type question struct {
	// title is what is about to change and how much of it. Names from the
	// storage go through quoted, here and below.
	title string
	// warnings are the risks and what cannot be undone, in a few words each.
	warnings []string
	// who gets or loses access.
	who string
	// conn is the name of the connection; "" where the title has it.
	conn string
	// details are the lines a person may want to check further.
	details []string
	// typed, if set, is what the person has to type.
	typed string
	// state is what the text does not show but the answer depends on, e.g.
	// a revision.
	state string
}

const (
	answerID = "confirm"
	typedID  = "name"
	// An answer to an older question is asked again.
	questionFor  = 15 * time.Minute
	maxQuestions = 100
)

var (
	errCannotAsk = errors.New("this needs the user's confirmation, and this MCP client cannot ask for it " +
		"(no elicitation support). Nothing was changed. The user can do it in the Octobucket application")
	errRefused = errors.New("the user did not confirm. Nothing was changed. " +
		"Do not try again unless the user asks for it")
	errTypedWrong = errors.New("the user typed another name than the one asked for. Nothing was changed")
)

func (q question) text() string {
	lines := []string{q.title}
	if len(q.warnings) > 0 {
		lines = append(lines, "WARNING: "+strings.Join(q.warnings, "; "))
	}
	if q.who != "" {
		lines = append(lines, q.who)
	}
	if q.conn != "" {
		lines = append(lines, "Connection: "+quoted(q.conn))
	}
	return strings.Join(append(lines, q.details...), "\n")
}

// needsAnswer stops a handler until the question is answered; the client
// then sends the call again and the handler starts over.
type needsAnswer struct {
	nonce string
	q     question
}

func (*needsAnswer) Error() string { return "waiting for the user's confirmation" }

// questions are those asked and not answered yet, by nonce.
type questions struct {
	now func() time.Time

	mu   sync.Mutex
	open map[string]openQuestion
}

type openQuestion struct {
	sum   [sha256.Size]byte
	asked time.Time
}

func newQuestions() *questions {
	return &questions{now: time.Now, open: make(map[string]openQuestion)}
}

func (qs *questions) ask(sum [sha256.Size]byte) (string, error) {
	qs.mu.Lock()
	defer qs.mu.Unlock()
	now := qs.now()
	for n, o := range qs.open {
		if now.Sub(o.asked) > questionFor {
			delete(qs.open, n)
		}
	}
	if len(qs.open) >= maxQuestions {
		return "", errors.New("too many confirmations are waiting for the user")
	}
	nonce := rand.Text()
	qs.open[nonce] = openQuestion{sum: sum, asked: now}
	return nonce, nil
}

// take ends the question of nonce and tells whether it was this one: an
// answer counts once, for the call and the state it was given for.
func (qs *questions) take(nonce string, sum [sha256.Size]byte) bool {
	qs.mu.Lock()
	defer qs.mu.Unlock()
	o, ok := qs.open[nonce]
	delete(qs.open, nonce)
	return ok && o.sum == sum && qs.now().Sub(o.asked) <= questionFor
}

// confirm returns nil once the person agreed to q. A handler calls it after
// reading everything q tells and before it changes anything; it runs from the
// start again with the answer, so what changed meanwhile is asked anew.
func (c *call) confirm(q question) error {
	if !c.canAsk() {
		return errCannotAsk
	}
	sum := c.sum(q)
	if nonce := c.req.Params.RequestState; nonce != "" {
		answer, ok := c.req.Params.InputResponses[answerID].(*mcp.ElicitResult)
		if !ok || answer == nil || answer.Action != "accept" {
			c.questions.take(nonce, sum)
			return errRefused
		}
		if c.questions.take(nonce, sum) {
			return checkTyped(q, answer)
		}
	}
	nonce, err := c.questions.ask(sum)
	if err != nil {
		return err
	}
	return &needsAnswer{nonce: nonce, q: q}
}

func checkTyped(q question, answer *mcp.ElicitResult) error {
	if q.typed == "" {
		return nil
	}
	if got, ok := answer.Content[typedID].(string); !ok || got != q.typed {
		return errTypedWrong
	}
	return nil
}

func (c *call) canAsk() bool {
	caps := c.req.ClientCapabilities()
	if caps == nil || caps.Elicitation == nil {
		return false
	}
	// Neither mode named means forms.
	return caps.Elicitation.Form != nil || caps.Elicitation.URL == nil
}

func (c *call) sum(q question) [sha256.Size]byte {
	// Decoded: the client may write the same arguments in another order.
	var args any
	_ = json.Unmarshal(c.req.Params.Arguments, &args)
	b, _ := json.Marshal([]any{c.req.Params.Name, args, q.text(), q.typed, q.state})
	return sha256.Sum256(b)
}

func (n *needsAnswer) result() *mcp.CallToolResult {
	props, required := map[string]any{}, []string{}
	if n.q.typed != "" {
		props[typedID] = map[string]any{
			"type": "string", "title": fmt.Sprintf("Type %s to confirm", quoted(n.q.typed)),
		}
		required = append(required, typedID)
	}
	return &mcp.CallToolResult{
		RequestState: n.nonce,
		InputRequests: mcp.InputRequestMap{answerID: &mcp.ElicitParams{
			Mode:    "form",
			Message: n.q.text(),
			RequestedSchema: map[string]any{
				"type": "object", "properties": props, "required": required,
			},
		}},
	}
}

// quoted shows a name from the storage in a question: line breaks, control
// and direction characters in it must not pass for the question's own text.
func quoted(s string) string { return fmt.Sprintf("%q", s) }

// quotedList is the first names of a list and how many follow, a line each.
func quotedList(names []string) []string {
	const shown = 20
	var lines []string
	for i, n := range names {
		if i == shown {
			return append(lines, fmt.Sprintf("  … and %d more", len(names)-shown))
		}
		lines = append(lines, "  "+quoted(n))
	}
	return lines
}
