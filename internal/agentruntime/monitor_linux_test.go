package agentruntime

import (
	"slices"
	"testing"
)

func TestLinuxHostParsing(t *testing.T) {
	dev := "  lo: 1 0 0 0 0 0 0 0 1 0 0 0 0 0 0 0\n  eth0: 100 1 2 3 4 5 6 7 200 9 10 11 12 13 14 15\n malformed: oops"
	if got := parseNetwork(dev); len(got) != 1 || got[0].Received != 100 || got[0].Sent != 200 ||
		got[0].Errors != 12 || got[0].Drops != 14 || got[0].Name != "eth0" {
		t.Fatalf("bad counters: %+v", got)
	}
	mounts := "/dev/a / ext4 rw\n/dev/b /srv/build\\040jobs xfs rw\n/dev/a /bind ext4 rw\nserver:/share /mnt nfs rw\n/dev/loop1 /snap squashfs ro"
	if got := localMounts(mounts); !slices.Equal(got, []string{"/", "/srv/build jobs"}) {
		t.Fatalf("bad mounts: %v", got)
	}
}
