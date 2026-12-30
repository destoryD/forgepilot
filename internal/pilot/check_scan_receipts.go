package pilot

import "io"

// CheckScanReceipts is a positive capability check for maintenance tools.
// Older schema-10 binaries accept this snapshot but silently drop receipts.
func CheckScanReceipts(mode string, input io.Reader) error {
	var e Engine
	raw, err := io.ReadAll(input)
	if err != nil || mode != "live" && mode != "demo" || !decodeStoredState(raw, &e.db) ||
		e.db.Mode != mode || len(e.db.ScanReceipts) == 0 {
		return errScanReceipt
	}
	return e.validateState()
}
