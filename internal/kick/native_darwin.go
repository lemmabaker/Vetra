//go:build darwin && cgo && vetra_kick

package kick

/*
#cgo darwin LDFLAGS: -lvetra_kick -liconv -lc++ -lz -framework Security -framework CoreFoundation -framework SystemConfiguration
#include <stdint.h>
extern void vetra_kick_relay(int32_t parent, uint32_t owner);
*/
import "C"
import "os"

const Available = true

func nativeStart() { C.vetra_kick_relay(C.int32_t(os.Getppid()), C.uint32_t(os.Geteuid())) }
