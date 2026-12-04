package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type part struct{ key, action string }

// shortcuts are short names for what is asked every day. Every action here only reads
// (a test holds them to the catalogue's classes): a shortcut never changes the box.
var shortcuts = map[string][]part{
	"apps":    {{"", "GET /v2/app_management/web/appgrid"}},
	"disks":   {{"", "GET /v1/disks"}},
	"storage": {{"", "GET /v1/storage"}},
	"status": {
		{"version", "GET /v1/sys/version/current"},
		{"utilization", "GET /v1/sys/utilization"},
		{"services", "GET /v2/casaos/health/services"},
	},
}

// runShortcut prints the answer of a one-action shortcut, or one object keyed by part.
func runShortcut(ctx context.Context, e env, b *box, name string) int {
	parts := shortcuts[name]
	if len(parts) == 1 {
		return runAction(ctx, e, b, "read", parts[0].action, nil, nil)
	}
	code := exitOK
	var out strings.Builder
	for i, p := range parts {
		a, refusal, err := fetch(ctx, b, "read", p.action, nil, nil)
		if err != nil {
			return e.fail(exitUsage, "%v", err)
		}
		value := string(a.Body)
		switch {
		case refusal != "":
			quoted, _ := json.Marshal(refusal)
			value, code = `{"error":`+string(quoted)+`}`, exitRefused
		case !accepted(a.Status):
			value, code = fmt.Sprintf(`{"error":"HTTP %d"}`, a.Status), exitRefused
		}
		sep := ","
		if i == 0 {
			sep = "{"
		}
		fmt.Fprintf(&out, "%s%q:%s", sep, p.key, value)
	}
	fmt.Fprintln(e.stdout, out.String()+"}")
	return code
}
