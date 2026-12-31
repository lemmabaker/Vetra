//go:build !darwin || !cgo || !vetra_kick

package kick

const Available = false

func nativeStart(byte) {}
