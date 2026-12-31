package catalog

import (
	"testing"
	"time"
)

func TestMofangFetchBudget(t *testing.T) {
	if MofangFetchBudget <= 60*time.Second {
		t.Fatalf("manual pull budget %s must exceed old 60s HTTP write timeout", MofangFetchBudget)
	}
	if MofangFetchBudget < 120*time.Second {
		t.Fatalf("pull budget %s below 120s minimum", MofangFetchBudget)
	}
	if MofangFetchBudget >= 3*time.Minute {
		t.Fatalf("pull budget %s must stay below 3-minute database lease", MofangFetchBudget)
	}
}
