//go:build !linux

package keystore

// Open returns the system credential store. Access errors are reported by
// the operation that encounters them; there is no file fallback.
func Open() (Store, error) {
	return systemStore{}, nil
}
