//go:build !linux && !darwin && !windows

package probe

// CollectProcessChain is a safe no-op on unsupported operating systems.
func CollectProcessChain(maxDepth int) []ProcessInfo {
	return nil
}
