package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/ReCasaOS/ReCasaOS-MCP/common"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// box is an open MCP session with a box's AI access module.
type box struct {
	session *mcp.ClientSession
	last    *atomic.Int32
}

// bearer adds the token to every request and remembers the last HTTP status: the SDK's
// errors do not carry it, and it tells a bad token from a box without the module.
type bearer struct {
	token string
	last  *atomic.Int32
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil {
		b.last.Store(int32(resp.StatusCode))
	}
	return resp, err
}

func dial(ctx context.Context, c conn) (*box, error) {
	last := &atomic.Int32{}
	client := mcp.NewClient(&mcp.Implementation{Name: "recasaos", Version: common.Version}, nil)
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: c.URL,
		HTTPClient: &http.Client{
			Transport: bearer{token: c.Token, last: last},
			// a redirection is never followed: the token is for the address the person gave, and no other
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		MaxRetries: -1, DisableStandaloneSSE: true, // one question, one answer: nothing to listen for
	}, nil)
	if err != nil {
		return nil, explain(int(last.Load()), c.URL, err, true)
	}
	return &box{session: session, last: last}, nil
}

// explain says what a failed exchange means for the person at the terminal.
func explain(status int, url string, err error, connecting bool) error {
	switch {
	case status >= 300 && status < 400:
		return fmt.Errorf("the box sends this request to another address (HTTP %d), and the token is not sent there: give the address the box itself answers on", status)
	case status == http.StatusUnauthorized, status == http.StatusTooManyRequests:
		return errors.New("the box refused this token: create one in the box's AI access card and run recasaos login again (after several refusals the box makes this computer wait a while)")
	case status == http.StatusForbidden:
		return errors.New("the box refused this connection (HTTP 403)")
	case status != 0 && !connecting:
		return fmt.Errorf("the box answered HTTP %d: %v", status, err)
	}
	switch status {
	case 0:
		return fmt.Errorf("%s cannot be reached: %v", url, err)
	default:
		return fmt.Errorf("this box has no AI access module, or the module is not running (HTTP %d): install it from the box's Modules page", status)
	}
}

// call runs one tool and gives the text of its answer; isError is the tool's own refusal.
func (b *box) call(ctx context.Context, tool string, args map[string]any) (text string, isError bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	b.last.Store(0)
	res, err := b.session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		switch status := int(b.last.Load()); status {
		case 0:
			if ctx.Err() != nil && (tool == "change" || tool == "destroy") {
				return "", false, fmt.Errorf("the box did not answer %s in time: it may or may not have been done, look before running it again", tool)
			}
			return "", false, fmt.Errorf("the box did not answer %s: %v", tool, err)
		case http.StatusRequestEntityTooLarge:
			return "the body is too large for the box", true, nil
		case http.StatusOK, http.StatusBadRequest:
			// the module's "no" to the request itself: a token of the read level has no change or destroy tool
			if strings.Contains(err.Error(), "unknown tool") {
				return "this token only reads: " + tool + " needs a token of the Everything level", true, nil
			}
			return fmt.Sprintf("the box refused %s: %v", tool, err), true, nil
		default:
			return "", false, explain(status, "the box", err, false)
		}
	}
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			text += t.Text
		}
	}
	return text, res.IsError, nil
}

func (b *box) close() { _ = b.session.Close() }
