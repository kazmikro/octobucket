//go:build !darwin

package rclone

// Helper is the octod entry of the macOS rclone guard; other systems stop
// rclone with the backend in the kernel and start no helper.
func Helper([]string) (code int, ok bool) { return 0, false }
