package maxprocs

import (
	"testing"
	"testing/fstest"
)

const (
	containerMount = "1 2 0:30 / /sys/fs/cgroup ro,nosuid - cgroup2 cgroup rw,nsdelegate\n"
	rootMount      = "20 1 8:1 / / rw,relatime shared:1 - ext4 /dev/sda1 rw\n"
)

func TestQuota(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  float64
		ok    bool
	}{
		{"container on v2", map[string]string{
			"proc/self/cgroup": "0::/\n", "proc/self/mountinfo": rootMount + containerMount,
			"sys/fs/cgroup/cpu.max": "50000 100000\n",
		}, 0.5, true},
		{"service on v2", map[string]string{
			"proc/self/cgroup": "0::/system.slice/pdbq.service\n", "proc/self/mountinfo": containerMount,
			"sys/fs/cgroup/system.slice/pdbq.service/cpu.max": "150000 100000\n",
			"sys/fs/cgroup/cpu.max":                           "10000 100000\n",
		}, 1.5, true},
		{"v2 without a limit", map[string]string{
			"proc/self/cgroup": "0::/\n", "proc/self/mountinfo": containerMount,
			"sys/fs/cgroup/cpu.max": "max 100000\n",
		}, 0, false},
		{"v2 root cgroup", map[string]string{"proc/self/cgroup": "0::/\n", "proc/self/mountinfo": containerMount}, 0, false},
		{"container on v1", map[string]string{
			"proc/self/cgroup": "5:cpuset:/docker/abc\n4:cpu,cpuacct:/docker/abc\n0::/other\n",
			"proc/self/mountinfo": "1 2 0:30 /docker/abc /sys/fs/cgroup/cpuset ro - cgroup cgroup rw,cpuset\n" +
				"3 2 0:31 /docker/abc /sys/fs/cgroup/cpu,cpuacct ro - cgroup cgroup rw,cpu,cpuacct\n" + containerMount,
			"sys/fs/cgroup/cpu,cpuacct/cpu.cfs_quota_us":  "100000\n",
			"sys/fs/cgroup/cpu,cpuacct/cpu.cfs_period_us": "100000\n",
		}, 1, true},
		{"v1 without a limit", map[string]string{
			"proc/self/cgroup":                    "4:cpu:/\n",
			"proc/self/mountinfo":                 "3 2 0:31 / /sys/fs/cgroup/cpu ro - cgroup cgroup rw,cpu\n",
			"sys/fs/cgroup/cpu/cpu.cfs_quota_us":  "-1\n",
			"sys/fs/cgroup/cpu/cpu.cfs_period_us": "100000\n",
		}, 0, false},
		{"mount of another cgroup skipped", map[string]string{
			"proc/self/cgroup": "0::/a/b\n",
			"proc/self/mountinfo": "1 2 0:30 /a/bc /mnt/x rw - cgroup2 cgroup rw\n" +
				`1 2 0:30 /a /mnt/my\040cgroup rw - cgroup2 cgroup rw` + "\n",
			"mnt/my cgroup/b/cpu.max": "20000 100000\n",
		}, 0.2, true},
		{"outside the cgroup namespace", map[string]string{
			"proc/self/cgroup": "0::/../init\n", "proc/self/mountinfo": containerMount,
			"sys/fs/cgroup/cpu.max": "50000 100000\n", "sys/fs/init/cpu.max": "50000 100000\n",
		}, 0, false},
		{"malformed", map[string]string{
			"proc/self/cgroup": "nonsense\n0::/\n", "proc/self/mountinfo": "short - x\n" + containerMount,
			"sys/fs/cgroup/cpu.max": "50000\n",
		}, 0, false},
		{"no cgroups", nil, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fstest.MapFS{}
			for name, data := range tc.files {
				root[name] = &fstest.MapFile{Data: []byte(data)}
			}
			if got, ok := quota(root); got != tc.want || ok != tc.ok {
				t.Errorf("quota = %v, %v, want %v, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestTooSmall(t *testing.T) {
	for _, tc := range []struct {
		quota float64
		procs int
		env   string
		want  bool
	}{
		{1, 2, "", true},
		{0.25, 2, "", true},
		{0.5, 2, "none", true},
		{0.5, 2, "0", true},
		{0.5, 2, "2", false},
		{1.01, 2, "", false},
		{2, 2, "", false},
		{1, 1, "", false},
		{1, 16, "", false},
	} {
		if got := tooSmall(tc.quota, tc.procs, tc.env); got != tc.want {
			t.Errorf("tooSmall(%v, %d, %q) = %v, want %v", tc.quota, tc.procs, tc.env, got, tc.want)
		}
	}
}
