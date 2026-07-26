package collect

import (
	"slices"
	"testing"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

func TestGetStateRefreshesAfterDemandChange(t *testing.T) {
	engine := NewEngine()
	engine.SetDemand(1, []string{state.ModMemory}, nil)
	first := engine.GetState()
	if first.Memory == nil {
		t.Fatal("first state did not include demanded memory data")
	}

	engine.SetDemand(1, []string{state.ModSystem}, nil)
	second := engine.GetState()
	if second.Seq <= first.Seq {
		t.Fatalf("state sequence did not advance after demand change: %d then %d", first.Seq, second.Seq)
	}
	if !slices.Equal(second.Modules, []string{state.ModSystem}) {
		t.Fatalf("state modules=%v, want fresh system-only state", second.Modules)
	}
	if second.System == nil || second.Memory != nil {
		t.Fatalf("state did not reflect new demand: system=%v memory=%v", second.System != nil, second.Memory != nil)
	}
}
