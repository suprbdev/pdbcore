package memlimit

import (
	"math"
	"runtime/debug"
	"testing"
	"testing/fstest"
)

const v2Mount = "1 2 0:30 / /sys/fs/cgroup ro,nosuid - cgroup2 cgroup rw,nsdelegate\n"

func TestLimit(t *testing.T) {
	v1 := func(limit string) map[string]string {
		return map[string]string{
			"proc/self/cgroup": "5:cpu:/docker/abc\n4:memory:/docker/abc\n0::/other\n",
			"proc/self/mountinfo": "3 2 0:31 /docker/abc /sys/fs/cgroup/cpu ro - cgroup cgroup rw,cpu\n" +
				"4 2 0:32 /docker/abc /sys/fs/cgroup/memory ro - cgroup cgroup rw,memory\n" + v2Mount,
			"sys/fs/cgroup/memory/memory.limit_in_bytes": limit,
		}
	}
	v2 := func(limit string) map[string]string {
		return map[string]string{"proc/self/cgroup": "0::/\n", "proc/self/mountinfo": v2Mount, "sys/fs/cgroup/memory.max": limit}
	}
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  int64
		ok    bool
	}{
		{"container on v2", v2("268435456\n"), 256 << 20, true},
		{"service on v2", map[string]string{
			"proc/self/cgroup": "0::/system.slice/pdbq.service\n", "proc/self/mountinfo": v2Mount,
			"sys/fs/cgroup/system.slice/pdbq.service/memory.max": "1073741824\n",
			"sys/fs/cgroup/memory.max":                           "1048576\n",
		}, 1 << 30, true},
		{"v2 without a limit", v2("max\n"), 0, false},
		{"v2 malformed", v2("12 34\n"), 0, false},
		{"v2 without the file", map[string]string{"proc/self/cgroup": "0::/\n", "proc/self/mountinfo": v2Mount}, 0, false},
		{"container on v1", v1("536870912\n"), 512 << 20, true},
		{"v1 without a limit", v1("9223372036854771712\n"), 0, false},
		{"v1 without a limit, 64 KiB pages", v1("9223372036854710272\n"), 0, false},
		{"no cgroups", nil, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fstest.MapFS{}
			for name, data := range tc.files {
				root[name] = &fstest.MapFile{Data: []byte(data)}
			}
			if got, ok := limit(root); got != tc.want || ok != tc.ok {
				t.Errorf("limit = %v, %v, want %v, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestFit(t *testing.T) {
	const none = math.MaxInt64
	for _, tc := range []struct {
		name            string
		limit           int64
		now             settings
		envLimit, envGC bool
		want            settings
	}{
		{"defaults", 1000 << 20, settings{none, 100}, false, false, settings{800 << 20, 400}},
		{"small container", 256 << 20, settings{none, 100}, false, false, settings{192 << 20, 400}},
		{"smallest container", 128 << 20, settings{none, 100}, false, false, settings{64 << 20, 400}},
		{"container too small", 128<<20 - 1, settings{none, 100}, false, false, settings{none, 100}},
		{"container too small, GOMEMLIMIT set", 100 << 20, settings{30 << 20, 100}, true, false, settings{30 << 20, 100}},
		{"GOGC set", 1000 << 20, settings{none, 50}, false, true, settings{800 << 20, 50}},
		{"GOGC set to the default", 1000 << 20, settings{none, 100}, false, true, settings{800 << 20, 100}},
		{"GOGC off", 1000 << 20, settings{none, -1}, false, true, settings{800 << 20, -1}},
		{"GOMEMLIMIT set", 1000 << 20, settings{500 << 20, 100}, true, false, settings{500 << 20, 400}},
		{"GOMEMLIMIT within the reserve", 1000 << 20, settings{900 << 20, 100}, true, false, settings{900 << 20, 100}},
		{"GOMEMLIMIT off", 1000 << 20, settings{none, 100}, true, false, settings{none, 100}},
		{"both set", 1000 << 20, settings{500 << 20, 200}, true, true, settings{500 << 20, 200}},
		{"both set by the program", 1000 << 20, settings{500 << 20, 200}, false, false, settings{500 << 20, 200}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := fit(tc.limit, tc.now, tc.envLimit, tc.envGC); got != tc.want {
				t.Errorf("fit = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestCurrentGCPercent(t *testing.T) {
	old := debug.SetGCPercent(150)
	t.Cleanup(func() { debug.SetGCPercent(old) })
	if got := currentGCPercent(); got != 150 {
		t.Errorf("GC percent = %d, want 150", got)
	}
	debug.SetGCPercent(-1)
	if got := currentGCPercent(); got != -1 {
		t.Errorf("GC percent = %d, want -1 when off", got)
	}
}

func TestValues(t *testing.T) {
	for _, tc := range []struct {
		limit int64
		want  int64
		ok    bool
	}{
		{100 << 20, 0, false},
		{128 << 20, 64 << 20, true},
		{256 << 20, 192 << 20, true},
		{1 << 30, 1<<30 - (1<<30)/5, true},
	} {
		got, gc, ok := Values(tc.limit)
		if got != tc.want || ok != tc.ok || ok && gc != 400 {
			t.Errorf("Values(%d) = %d, %d, %v, want %d, 400, %v", tc.limit, got, gc, ok, tc.want, tc.ok)
		}
	}
}
