package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// call is a run command once read: the action, its parameters and its body.
type call struct {
	action    string
	params    map[string]any
	body      json.RawMessage
	yes       bool
	stdinUsed bool // the body came from the standard input: no question can be asked there
}

func parseSearch(args []string) (query string, limit int, err error) {
	limit = 10
	var words []string
	for i := 0; i < len(args); i++ {
		if args[i] != "--limit" {
			words = append(words, args[i])
			continue
		}
		i++
		if i == len(args) {
			return "", 0, errors.New("--limit takes a number from 1 to 20")
		}
		if limit, err = strconv.Atoi(args[i]); err != nil || limit < 1 || limit > 20 {
			return "", 0, errors.New("--limit takes a number from 1 to 20")
		}
	}
	if len(words) == 0 {
		return "", 0, errors.New(`search takes a few words, e.g. recasaos search disk space`)
	}
	return strings.Join(words, " "), limit, nil
}

// parseCall reads `"<action>" [name=value ...] [--body <json>|@file|-] [--yes]`.
func parseCall(args []string, stdin io.Reader) (call, error) {
	var c call
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--yes":
			c.yes = true
		case a == "--body":
			i++
			if i == len(args) || c.body != nil {
				return call{}, errors.New("--body takes one JSON value, @file or -")
			}
			raw, err := readBody(args[i], stdin)
			if err != nil {
				return call{}, err
			}
			c.body, c.stdinUsed = raw, args[i] == "-"
		case strings.HasPrefix(a, "--"):
			return call{}, fmt.Errorf("unknown option %s", a)
		case c.action == "":
			c.action = a
		default:
			name, value, ok := strings.Cut(a, "=") // the first "=": a value may hold others
			if !ok || name == "" {
				return call{}, fmt.Errorf("%q is not a parameter: write name=value", a)
			}
			if c.params == nil {
				c.params = map[string]any{}
			}
			// a name given twice is a list
			switch old := c.params[name].(type) {
			case nil:
				c.params[name] = value
			case string:
				c.params[name] = []any{old, value}
			case []any:
				c.params[name] = append(old, value)
			}
		}
	}
	if c.action == "" {
		return call{}, errors.New(`an action is missing, e.g. "GET /v1/disks": find one with recasaos search`)
	}
	return c, nil
}

func readBody(arg string, stdin io.Reader) (json.RawMessage, error) {
	raw := []byte(arg)
	var err error
	switch {
	case arg == "-":
		raw, err = io.ReadAll(stdin)
	case strings.HasPrefix(arg, "@"):
		raw, err = os.ReadFile(arg[1:])
	}
	if err != nil {
		return nil, fmt.Errorf("the body cannot be read: %v", err)
	}
	raw = bytes.TrimSpace(raw)
	// the tools take an object or a list, nothing else
	if !json.Valid(raw) || (raw[0] != '{' && raw[0] != '[') {
		return nil, errors.New("the body is not a JSON object or list")
	}
	return raw, nil
}

// printTool runs a tool whose answer is JSON already (search, describe) and prints it.
func printTool(ctx context.Context, e env, b *box, tool string, args map[string]any) int {
	text, isError, err := b.call(ctx, tool, args)
	switch {
	case err != nil:
		return e.fail(exitUsage, "%v", err)
	case isError:
		return e.fail(exitRefused, "%s", text)
	}
	fmt.Fprintln(e.stdout, text)
	return exitOK
}

// answer is what the box said to one action.
type answer struct {
	Status    int             `json:"status"`
	Body      json.RawMessage `json:"body"`
	Truncated bool            `json:"truncated"`
}

// fetch runs one action. refusal is the module's own "no" (a class the token cannot use,
// an unknown action): then there is no answer of the box.
func fetch(ctx context.Context, b *box, tool, action string, params map[string]any, body json.RawMessage) (a answer, refusal string, err error) {
	args := map[string]any{"action": action}
	if params != nil {
		args["params"] = params
	}
	if body != nil {
		args["body"] = body
	}
	text, isError, err := b.call(ctx, tool, args)
	if err != nil {
		return answer{}, "", err
	}
	// a body the box sent keeps its digits: a large id must not become a float
	if json.Unmarshal([]byte(text), &a) != nil || a.Status == 0 {
		if isError {
			return answer{}, text, nil
		}
		return answer{}, "", fmt.Errorf("the box's answer was not understood: %s", text)
	}
	if a.Body == nil {
		a.Body = json.RawMessage("null")
	}
	return a, "", nil
}

func accepted(status int) bool { return status >= 200 && status < 300 }

// runAction runs one action with a run tool (read, change, destroy) and prints the box's answer.
func runAction(ctx context.Context, e env, b *box, tool, action string, params map[string]any, body json.RawMessage) int {
	a, refusal, err := fetch(ctx, b, tool, action, params, body)
	switch {
	case err != nil:
		return e.fail(exitUsage, "%v", err)
	case refusal != "":
		return e.fail(exitRefused, "%s", refusal)
	}
	fmt.Fprintf(e.stdout, "%s\n", a.Body)
	if a.Truncated {
		fmt.Fprintln(e.stderr, "recasaos: the answer was too long and is truncated")
	}
	if !accepted(a.Status) {
		return e.fail(exitRefused, "the box answered HTTP %d", a.Status)
	}
	return exitOK
}
