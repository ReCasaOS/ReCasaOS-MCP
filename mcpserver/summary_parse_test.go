package mcpserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseUtilization(t *testing.T) {
	u, err := parseUtilization([]byte(`{"success":200,"data":{"cpu":{"percent":23.1,"num":2,"per_core":[21,25.2],"temperature":41,"model":"intel"},"mem":{"total":16,"available":10,"used":6,"free":1},"net":[{"name":"eth0","bytesSent":100,"bytesRecv":300},{"name":"wlan0","bytesSent":20,"bytesRecv":40}],"gpu":[{"index":0,"address":"0000:00:02.0","vendor":"intel","name":"UHD 630","load":8}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if u.CPU.Percent != 23.1 || !reflect.DeepEqual(u.CPU.Cores, []float64{21, 25.2}) {
		t.Errorf("cpu = %+v", u.CPU)
	}
	if u.CPU.Temperature == nil || *u.CPU.Temperature != 41 || u.CPU.Model != nil {
		t.Errorf("cpu temperature/model = %+v", u.CPU)
	}
	if *u.Memory != (Memory{16, 6, 10}) {
		t.Errorf("memory = %+v", u.Memory)
	}
	if u.Sent != 120 || u.Received != 340 {
		t.Errorf("net = %d %d", u.Sent, u.Received)
	}
	g := u.GPU[0]
	if g.ID != "0000:00:02.0" || g.Name != "UHD 630" || g.Vendor != "intel" || *g.Load != 8 || g.Temperature != nil {
		t.Errorf("gpu = %+v", g)
	}
}

func TestParseUtilizationWithoutSensorOrCard(t *testing.T) {
	u, err := parseUtilization([]byte(`{"data":{"cpu":{"percent":5,"temperature":0},"mem":{"total":1,"available":1,"used":0},"net":[]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if u.CPU.Temperature != nil || u.CPU.Cores != nil {
		t.Errorf("cpu = %+v", u.CPU)
	}
	if u.GPU == nil || len(u.GPU) != 0 {
		t.Errorf("gpu = %#v", u.GPU)
	}
}

func TestParseUtilizationGPUWithoutAddress(t *testing.T) {
	u, err := parseUtilization([]byte(`{"data":{"cpu":{},"mem":{},"gpu":[{"index":1,"address":"","vendor":"nvidia","name":"T400","memory_used":5,"memory_total":10,"temperature":50}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	g := u.GPU[0]
	if g.ID != "1" || *g.MemoryUsed != 5 || *g.MemoryTotal != 10 || *g.Temperature != 50 {
		t.Errorf("gpu = %+v", g)
	}
}

func TestParseDisks(t *testing.T) {
	got, err := parseDisks([]byte(`{"data":{"disks":[{"name":"sda","model":"WDC","temperature":34,"smart_status":"passed","health":"true"},{"name":"sdb","model":"","temperature":0,"smart_status":"unavailable","health":"true"},{"name":"sdc","model":"","temperature":40,"smart_status":"failed","health":"false"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	f := func(v float64) *float64 { return &v }
	m := "WDC"
	want := []Disk{
		{"sda", &m, f(34), "passed", true},
		{"sdb", nil, nil, "unavailable", true},
		{"sdc", nil, f(40), "failed", false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

func TestParseStorage(t *testing.T) {
	got, err := parseStorage([]byte(`{"data":[{"path":"/dev/sda","children":[{"label":"DATA","mount_point":"/DATA","size":"3600","used":"1200","avail":"2400"},{"label":"","mount_point":"/media/x","size":"","used":"","avail":""}]},{"path":"/dev/md0","children":[{"label":"RAID","mount_point":"/mnt/raid","size":"10","used":"4","avail":"6"}]},{"children":[{"label":"","mount_point":"/","size":"58","used":"21","avail":"37"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []Volume{{"DATA", "/DATA", "sda", 3600, 1200, 2400}, {"RAID", "/mnt/raid", "md0", 10, 4, 6}, {"/", "/", "", 58, 21, 37}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

func TestParseVersion(t *testing.T) {
	v, up, err := parseVersion([]byte(`{"data":{"current_version":"0.5.281","need_update":true,"version":{"version":"v0.5.282"}}}`))
	if err != nil || *v != "0.5.281" || !up.Available || *up.Latest != "0.5.282" {
		t.Errorf("got %v %+v %v", v, up, err)
	}
	v, up, err = parseVersion([]byte(`{"data":{"current_version":"0.5.281","need_update":false,"image_managed":true,"version":{}}}`))
	if err != nil || *v != "0.5.281" || up.Available || up.Latest != nil {
		t.Errorf("got %v %+v %v", v, up, err)
	}
}

func TestParsersRefuseWhatIsNotJSON(t *testing.T) {
	b := []byte("<html>")
	if _, err := parseUtilization(b); err == nil {
		t.Error("parseUtilization")
	}
	if _, err := parseDisks(b); err == nil {
		t.Error("parseDisks")
	}
	if _, err := parseStorage(b); err == nil {
		t.Error("parseStorage")
	}
	if _, _, err := parseVersion(b); err == nil {
		t.Error("parseVersion")
	}
}

func writeFile(t *testing.T, root, name, body string) {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadLocal(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "proc/cpuinfo", "processor\t: 0\nmodel name\t: Intel(R) Core(TM) i5-8500 CPU @ 3.00GHz\n")
	writeFile(t, root, "proc/uptime", "1036800.42 2000.00\n")
	writeFile(t, root, "proc/loadavg", "0.42 0.51 0.48 1/123 456\n")
	writeFile(t, root, "var/run/reboot-required", "")
	l := readLocal(root)
	if l.Model == nil || *l.Model != "Intel(R) Core(TM) i5-8500 CPU @ 3.00GHz" {
		t.Errorf("model = %v", l.Model)
	}
	if l.Uptime == nil || *l.Uptime != 1036800 {
		t.Errorf("uptime = %v", l.Uptime)
	}
	if l.Load == nil || *l.Load != (Load{0.42, 0.51, 0.48}) {
		t.Errorf("load = %v", l.Load)
	}
	if !l.Reboot {
		t.Error("reboot")
	}
}

func TestReadLocalOnABoardWithNothing(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "proc/cpuinfo", "processor\t: 0\nBogoMIPS\t: 108.00\n")
	l := readLocal(root)
	if l.Model != nil || l.Uptime != nil || l.Load != nil || l.Reboot {
		t.Errorf("local = %+v", l)
	}
}

func TestRate(t *testing.T) {
	var r rate
	t0 := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	if got := r.next(100, 300, t0); got != nil {
		t.Errorf("first = %+v", got)
	}
	if got := r.next(1100, 2300, t0.Add(10*time.Second)); got == nil || *got != (Network{Up: 100, Down: 200}) {
		t.Errorf("second = %+v", got)
	}
	if got := r.next(50, 50, t0.Add(20*time.Second)); got != nil {
		t.Errorf("counter back = %+v", got)
	}
	if got := r.next(150, 150, t0.Add(30*time.Second)); got == nil || *got != (Network{10, 10}) {
		t.Errorf("after reset = %+v", got)
	}
	if got := r.next(9150, 9150, t0.Add(151*time.Second)); got != nil {
		t.Errorf("stale = %+v", got)
	}
	// a reading older than the stored one gives nothing and replaces nothing
	if got := r.next(1, 1, t0.Add(140*time.Second)); got != nil {
		t.Errorf("older = %+v", got)
	}
	if got := r.next(9250, 9350, t0.Add(161*time.Second)); got == nil || *got != (Network{10, 20}) {
		t.Errorf("after older = %+v", got)
	}
	// 90 s apart still gives a rate
	if got := r.next(10150, 11150, t0.Add(251*time.Second)); got == nil || *got != (Network{10, 20}) {
		t.Errorf("90 s = %+v", got)
	}
	// 121 s apart gives none
	if got := r.next(20000, 20000, t0.Add(372*time.Second)); got != nil {
		t.Errorf("121 s = %+v", got)
	}
}

func TestSummaryListsMarshalAsEmptyArrays(t *testing.T) {
	b, err := json.Marshal(Summary{Schema: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"gpu":[]`, `"volumes":[]`, `"disks":[]`, `"errors":[]`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("%s missing in %s", k, b)
		}
	}
}
