// Test-only access to the captured-table override.
//
// The compositor's table resolution consults capturedTables before the
// measured tables, so the tests that pin measured behaviour can install exact
// per-face maps captured from the reference service and so render tests can
// prove the hook is wired. Production never installs a table: the shipped
// tables are in measuredTables and no runtime path calls the installer, which
// is why the hook is unexported and lives in a test file rather than on the
// production hot path's surface.

package skin

// installCapturedTables replaces the generated and measured sampling tables
// with tables captured from the reference service. A nil or empty map removes
// the override and restores the built-in tables.
//
// Keys are normalised through basePartName, so a capture may use either the
// base part name or the "_overlay" name and will serve both layers of the same
// box. Installing a key twice (through both spellings) is a caller bug; the
// last one in map iteration order wins, so install one spelling per geometry.
//
// Callers must clear the override with a defer, or the tables leak into later
// tests in the package. The map must not be mutated after the call.
func installCapturedTables(t map[SampleKey]SampleTable) {
	if len(t) == 0 {
		capturedTables.Store(nil)
		return
	}
	norm := make(map[SampleKey]SampleTable, len(t))
	for k, v := range t {
		k.Part = basePartName(k.Part)
		norm[k] = v
	}
	capturedTables.Store(&norm)
}
