package data

import "testing"

func TestIsPublished(t *testing.T) {
	for _, tc := range []struct {
		current int
		want    bool
	}{{0, false}, {-1, false}, {1, true}, {7, true}} {
		if got := isPublished(tc.current); got != tc.want {
			t.Errorf("isPublished(%d) = %v, want %v", tc.current, got, tc.want)
		}
	}
}
