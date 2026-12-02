//go:build !windows

package session

func isTransientSharingErr(error) bool {
	return false
}
