package vault

import "testing"

// However large the plan, a run writes the index a bounded number of times:
// the index is written whole each time, so a fixed batch made the cost grow
// with the square of the vault.
func TestOrganizeBatchBoundsTheIndexWrites(t *testing.T) {
	for _, moves := range []int{1, 499, 500, 9_999, 10_001, 108_536, 1_000_000} {
		batch := organizeBatchFor(moves)
		if batch < organizeBatch {
			t.Errorf("%d moves go %d to a write, want at least %d", moves, batch, organizeBatch)
		}
		if writes := (moves + batch - 1) / batch; writes > organizeWrites {
			t.Errorf("%d moves take %d writes, want at most %d", moves, writes, organizeWrites)
		}
	}
}
