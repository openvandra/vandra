package exit

import (
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestPlanWindowStableGroups(t *testing.T) {
	for _, family := range []string{"gemini", "3p"} {
		for _, period := range []string{"weekly", "5h"} {
			w := &apppb.LimitWindow{Id: family + "-" + period, Group: "private"}
			first := PlanWindow(w)
			w.Group, w.ResetsAtMs = "renamed", 123
			next := PlanWindow(PlanWindow(w))
			if first.Group != family || next.Group != family || first.Id != next.Id || first.Id == w.Id {
				t.Fatalf("%v -> %v", first, next)
			}
		}
	}
}
