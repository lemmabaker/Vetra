package telegram

// MTProxy transport adapter based on Flowseal/tg-ws-proxy (MIT).
// See licenses/Flowseal-TG-WS-Proxy.txt and core.telegram.org/mtproto/transports.
// Only the two transport layers terminate here. Vetra is never an MTProto
// account endpoint and has no access to the client's Telegram auth key.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"slices"
)

type mtHeader [64]byte

type mtStreams struct {
	forward cipher.Stream // client to DC, after the 64-byte transport header
	reverse cipher.Stream // DC to client, starts at byte zero
}

func (h mtHeader) streams(secret []byte) mtStreams {
	var material [48]byte
	copy(material[:], h[8:56])
	stream := func() cipher.Stream {
		key := [32]byte(material[:32])
		if len(secret) != 0 {
			key = sha256.Sum256(append(key[:], secret...))
		}
		block, err := aes.NewCipher(key[:])
		if err != nil {
			panic("invalid fixed AES key size")
		}
		return cipher.NewCTR(block, material[32:])
	}
	forward := stream()
	slices.Reverse(material[:])
	return mtStreams{forward: forward, reverse: stream()}
}

type mtTarget struct {
	tag uint32
	dc  int16 // negative for media
}

func (t mtTarget) id() int {
	n := int(t.dc)
	if n < 0 {
		return -n
	}
	return n
}

// The signed DC index selects one of a small number of Telegram services.
// A client cannot supply an address, port, path or hostname.
func (h mtHeader) accept(secret [16]byte) (mtTarget, mtStreams, bool) {
	streams := h.streams(secret[:])
	streams.forward.XORKeyStream(h[:], h[:])
	t := mtTarget{binary.LittleEndian.Uint32(h[56:]), int16(binary.LittleEndian.Uint16(h[60:]))}
	switch t.tag {
	case 0xdddddddd, 0xeeeeeeee, 0xefefefef:
		if _, ok := dcAddresses[t.id()]; ok {
			return t, streams, true
		}
	}
	return mtTarget{}, mtStreams{}, false
}

func (h mtHeader) reserved() bool {
	if h[0] == 0xef || binary.LittleEndian.Uint32(h[4:8]) == 0 {
		return true
	}
	switch string(h[:4]) {
	case "HEAD", "POST", "GET ", "OPTI", "\xee\xee\xee\xee", "\xdd\xdd\xdd\xdd", "\x16\x03\x01\x02":
		return true
	}
	return false
}

// Use fresh random material for every outgoing connection. Only the final
// eight bytes of the header are replaced with their transformed values.
func (t mtTarget) relayHeader() (mtHeader, mtStreams) {
	var h mtHeader
	for {
		rand.Read(h[:])
		if !h.reserved() {
			break
		}
	}
	streams := h.streams(nil)
	tail := h
	binary.LittleEndian.PutUint32(tail[56:], t.tag)
	binary.LittleEndian.PutUint16(tail[60:], uint16(t.dc))
	streams.forward.XORKeyStream(tail[:], tail[:])
	copy(h[56:], tail[56:])
	return h, streams
}
