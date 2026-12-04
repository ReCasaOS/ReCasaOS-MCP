// recasaos drives a box from a terminal. It is a client of the box's AI access module:
// the same token, the same classes of actions and the same journal as an assistant.
package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/ReCasaOS/ReCasaOS-MCP/common"
	"golang.org/x/term"
)

const usage = `recasaos drives a ReCasaOS box through its AI access module.

  recasaos login <box address>         ask for a token of the box's AI access card and keep it
  recasaos search <words> [--limit n]  find actions
  recasaos describe "<action>"         how to call one action
  recasaos read    "<action>" [name=value ...] [--body <json> | --body @file | --body -]
  recasaos change  "<action>" ...
  recasaos destroy "<action>" ... [--yes]
  recasaos status | apps | disks | storage
  recasaos version

The answer is JSON on the standard output. Exit code: 0 the box accepted, 1 it refused,
2 the command, the connection or the token is wrong.
RECASAOS_URL and RECASAOS_TOKEN, when both are set, replace what login kept.
`

// Exit codes.
const (
	exitOK      = 0
	exitRefused = 1
	exitUsage   = 2
)

// callTimeout bounds one exchange with the box. It is longer than the module's own wait for
// the box (60 s), so that the module's answer is the one the person reads.
const callTimeout = 100 * time.Second

// env is what a command reads and writes: the process's, or a test's.
type env struct {
	args           []string
	getenv         func(string) string
	stdin          io.Reader
	stdout, stderr io.Writer
	tty            bool   // stdin is a terminal: a question can be asked
	configDir      string // the user's configuration folder
	readSecret     func() (string, error)
}

func main() {
	stdin := bufio.NewReader(os.Stdin)
	fd := int(os.Stdin.Fd())
	tty := term.IsTerminal(fd)
	dir, _ := os.UserConfigDir()
	os.Exit(run(env{
		args: os.Args[1:], getenv: os.Getenv, stdin: stdin, stdout: os.Stdout, stderr: os.Stderr, tty: tty, configDir: dir,
		readSecret: func() (string, error) {
			if tty {
				b, err := term.ReadPassword(fd)
				fmt.Fprintln(os.Stderr)
				return string(b), err
			}
			line, err := stdin.ReadString('\n')
			if line != "" {
				err = nil
			}
			return line, err
		},
	}))
}

func (e env) fail(code int, format string, a ...any) int {
	fmt.Fprintf(e.stderr, "recasaos: "+format+"\n", a...)
	return code
}

func run(e env) int {
	if len(e.args) == 0 {
		fmt.Fprint(e.stderr, usage)
		return exitUsage
	}
	cmd, args := e.args[0], e.args[1:]
	switch cmd {
	case "help", "-h", "--help":
		fmt.Fprint(e.stderr, usage)
		return exitOK
	case "version":
		fmt.Fprintf(e.stdout, "{\"version\":%q}\n", common.Version)
		return exitOK
	case "login":
		return login(e, args)
	}
	_, shortcut := shortcuts[cmd]
	if !shortcut && !strings.Contains(" search describe read change destroy ", " "+cmd+" ") {
		return e.fail(exitUsage, "unknown command %q; run recasaos help", cmd)
	}

	// everything wrong with the command is said before the box is reached
	var do func(context.Context, *box) int
	switch {
	case shortcut:
		if len(args) != 0 {
			return e.fail(exitUsage, "%s takes no argument", cmd)
		}
		do = func(ctx context.Context, b *box) int { return runShortcut(ctx, e, b, cmd) }
	case cmd == "search":
		query, limit, err := parseSearch(args)
		if err != nil {
			return e.fail(exitUsage, "%v", err)
		}
		do = func(ctx context.Context, b *box) int {
			return printTool(ctx, e, b, "search_actions", map[string]any{"query": query, "limit": limit})
		}
	case cmd == "describe":
		if len(args) != 1 {
			return e.fail(exitUsage, `describe takes one action, e.g. recasaos describe "GET /v1/disks"`)
		}
		do = func(ctx context.Context, b *box) int {
			return printTool(ctx, e, b, "describe_action", map[string]any{"action": args[0]})
		}
	default:
		c, err := parseCall(args, e.stdin)
		if err != nil {
			return e.fail(exitUsage, "%v", err)
		}
		if cmd != "destroy" && c.yes {
			return e.fail(exitUsage, "--yes is only for destroy")
		}
		if cmd == "destroy" && !c.yes {
			if !e.tty || c.stdinUsed {
				return e.fail(exitUsage, "destroy asks for a confirmation and there is no terminal to ask on: add --yes to go on without it")
			}
			fmt.Fprintf(e.stderr, "This can destroy data or stop services: %s. Type yes to go on: ", c.action)
			line, _ := bufio.NewReader(e.stdin).ReadString('\n')
			if strings.TrimSpace(line) != "yes" {
				return e.fail(exitUsage, "not confirmed, nothing was done")
			}
		}
		do = func(ctx context.Context, b *box) int { return runAction(ctx, e, b, cmd, c.action, c.params, c.body) }
	}

	conn, err := loadConn(e)
	if err != nil {
		return e.fail(exitUsage, "%v", err)
	}
	ctx := context.Background()
	b, err := dial(ctx, conn)
	if err != nil {
		return e.fail(exitUsage, "%v", err)
	}
	defer b.close()
	return do(ctx, b)
}

func login(e env, args []string) int {
	if len(args) != 1 {
		return e.fail(exitUsage, "login takes the box's address, e.g. recasaos login http://192.168.1.20")
	}
	url, err := endpoint(args[0])
	if err != nil {
		return e.fail(exitUsage, "%v", err)
	}
	fmt.Fprint(e.stderr, "Token (from the box's AI access card): ")
	token, err := e.readSecret()
	token = strings.TrimSpace(token)
	if err != nil || token == "" {
		return e.fail(exitUsage, "no token was given")
	}
	c := conn{URL: url, Token: token}
	b, err := dial(context.Background(), c)
	if err != nil {
		return e.fail(exitUsage, "%v", err)
	}
	b.close()
	if err := saveConn(e, c); err != nil {
		return e.fail(exitUsage, "the token is good but could not be kept: %v", err)
	}
	fmt.Fprintf(e.stderr, "Connected to %s.\n", url)
	return exitOK
}
