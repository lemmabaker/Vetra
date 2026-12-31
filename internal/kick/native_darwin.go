//go:build darwin && cgo && vetra_kick

package kick

/*
#cgo darwin LDFLAGS: -lvetra_kick -liconv -lc++ -lz -framework Security -framework CoreFoundation -framework SystemConfiguration
#include <stdint.h>
extern void vetra_kick_relay(uint8_t scope);
*/
import "C"

const Available = true

func nativeStart(s byte) { C.vetra_kick_relay(C.uint8_t(s)) }
