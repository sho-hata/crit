package session

import "testing"

// changeRequestFoci are daemon foci for every change-request key shape
// focusKeyFor produces. Comments stamped from a scope derived from one of
// them must be visible in that same focus (#1234).
var changeRequestFoci = []struct {
	name    string
	focus   Focus
	wantKey string
}{
	{
		name: "bare github pull request",
		focus: Focus{Kind: FocusRange, PRNumber: 42, BaseSHA: "b", HeadSHA: "h",
			DiffScope: DiffScopeLayer},
		wantKey: "pr:42",
	},
	{
		name:    "range without change number",
		focus:   Focus{Kind: FocusRange, BaseSHA: "b", HeadSHA: "h", DiffScope: DiffScopeLayer},
		wantKey: "range:b..h",
	},
}

func TestScopeFromFocusStampsVisibleComments(t *testing.T) {
	for _, tc := range changeRequestFoci {
		t.Run(tc.name, func(t *testing.T) {
			scope := ScopeFromFocus(tc.focus, string(tc.focus.DiffScope))
			c := StampWithFocus(Comment{ID: "c1"}, scope.AsFocus())
			if c.FocusKey != tc.wantKey {
				t.Fatalf("stamped key = %q, want %q", c.FocusKey, tc.wantKey)
			}
			if !visibleInFocus(c, tc.focus) {
				t.Fatalf("comment stamped %+v is hidden in its own focus %+v", c, tc.focus)
			}
		})
	}
}

// TestPullScopeForStampsVisibleComments covers crit pull, the hosted comment
// merge and crit push's discussion refresh: they all stamp through
// PullScopeFor(...).AsFocus(). Pulled comments are always layer-scoped, so the
// check uses the layer view of each focus.
func TestPullScopeForStampsVisibleComments(t *testing.T) {
	for _, tc := range changeRequestFoci {
		t.Run(tc.name, func(t *testing.T) {
			f := tc.focus
			f.DiffScope = DiffScopeLayer
			c := StampWithFocus(Comment{ID: "c1"}, PullScopeFor(&f, nil).AsFocus())
			if !visibleInFocus(c, f) {
				t.Fatalf("pulled comment %+v is hidden in focus %+v", c, f)
			}
		})
	}
}
