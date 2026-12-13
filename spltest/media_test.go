package spltest

import (
	"errors"
	"testing"

	"p3/spl"
)

// end to end
// Join refuses a member whose MediaHash differs from the group's.

// TestJoinMediaCheck: a member with a different video is refused by Join;
// one with the same video joins. The leader must be up first.
func TestJoinMediaCheck(t *testing.T) {
	ids := []string{"m0", "m1", "m2"}
	net := NewNetwork(ids)
	peers := map[string]string{"m0": "m0", "m1": "m1", "m2": "m2"}
	join := func(id, hash string) (spl.Session, error) {
		cfg := spl.Config{Leader: "m0", ID: id, Peers: peers, MediaHash: hash}
		return spl.Join(cfg, net.Transport(id), NewVClock(0, 0))
	}

	leader, err := join("m0", "movie")
	if err != nil {
		t.Fatalf("leader Join: %v", err)
	}
	defer leader.Leave()

	if s, err := join("m1", "other movie"); !errors.Is(err, spl.ErrMediaMismatch) {
		if s != nil {
			s.Leave()
		}
		t.Fatalf("Join with a different video: err = %v, want ErrMediaMismatch", err)
	}

	s, err := join("m2", "movie")
	if err != nil {
		t.Fatalf("Join with the same video: %v", err)
	}
	s.Leave()
}
