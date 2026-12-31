package telegram

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"testing"
	"time"
)

// Independent client/DC ends of the documented transport, for tests only.
func fixtureStreams(h mtHeader, secret []byte) (cipher.Stream, cipher.Stream) {
	ctr := func(b []byte) cipher.Stream {
		k := b[:32]
		if len(secret) > 0 {
			digest := sha256.New()
			digest.Write(k)
			digest.Write(secret)
			k = digest.Sum(nil)
		}
		block, _ := aes.NewCipher(k)
		return cipher.NewCTR(block, b[32:48])
	}
	var reverse [48]byte
	for i := range reverse {
		reverse[i] = h[55-i]
	}
	return ctr(h[8:56]), ctr(reverse[:])
}

func fixtureInit(t mtTarget, key [16]byte) (mtHeader, cipher.Stream, cipher.Stream) {
	var h mtHeader
	rand.Read(h[:])
	h[0] = 1
	binary.LittleEndian.PutUint32(h[56:60], t.tag)
	binary.LittleEndian.PutUint16(h[60:62], uint16(t.dc))
	tx, rx := fixtureStreams(h, key[:])
	raw := h
	tx.XORKeyStream(h[:], h[:])
	copy(h[:56], raw[:56])
	return h, tx, rx
}

func TestMTTransport(t *testing.T) {
	var secret [16]byte
	rand.Read(secret[:])
	for _, dc := range []int16{1, -2, 3, 4, -5, 203, -203} {
		for _, tag := range []uint32{0xeeeeeeee, 0xdddddddd, 0xefefefef} {
			target := mtTarget{tag, dc}
			header, tx, rx := fixtureInit(target, secret)
			got, local, ok := header.accept(secret)
			if !ok || got != target {
				t.Fatal("client init")
			}
			h, remote := got.relayHeader()
			if h.reserved() || bytes.Equal(header[8:56], h[8:56]) {
				t.Fatal("invalid outgoing header")
			}
			receive, send := fixtureStreams(h, nil)
			receive.XORKeyStream(h[:], h[:])
			if binary.LittleEndian.Uint32(h[56:]) != tag || int16(binary.LittleEndian.Uint16(h[60:])) != dc {
				t.Fatal("DC or transport changed")
			}
			for _, dir := range [][]cipher.Stream{{tx, local.forward, remote.forward, receive}, {send, remote.reverse, local.reverse, rx}} {
				msg := make([]byte, 35791)
				rand.Read(msg)
				b := bytes.Clone(msg)
				for i, s := range dir {
					k := 17 + i*61
					s.XORKeyStream(b[:k], b[:k])
					s.XORKeyStream(b[k:], b[k:])
				}
				if !bytes.Equal(b, msg) {
					t.Fatal("stream corruption")
				}
			}
		}
	}
}

func TestMTTargetRestrictions(t *testing.T) {
	for _, target := range []mtTarget{{0xdddddddd, 0}, {0xdddddddd, 6}, {0xdddddddd, -32768}, {0xeeefefef, 2}, {0, 1}, {0xdddddddd, 10002}} {
		h, _, _ := fixtureInit(target, [16]byte{1})
		if _, _, ok := h.accept([16]byte{1}); ok {
			t.Fatal("invalid target accepted")
		}
	}
	h, _, _ := fixtureInit(mtTarget{0xdddddddd, 2}, [16]byte{1})
	if _, _, ok := h.accept([16]byte{2}); ok {
		t.Fatal("bad secret accepted")
	}
}

func localConn(t *testing.T, p LocalProfile) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp4", "127.0.0.1:"+strconv.Itoa(p.Port), time.Second)
	if err != nil {
		t.Fatal("loopback connection failed")
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(4 * time.Second))
	return c
}

// Opt-in live interoperability check. A fresh, unauthenticated req_pq_multi
// checks that Telegram returns resPQ with the test nonce. Nothing else is
// processed, stored or sent, and no Telegram account or saved profile is used.
func TestLocalTelegramLive(t *testing.T) {
	mode := os.Getenv("VETRA_TEST_TELEGRAM")
	if mode != "1" && mode != "extended" {
		t.Skip("live transport check is opt-in")
	}
	targets := []int16{2, -2, 4, -4}
	if mode == "extended" {
		targets = []int16{1, 3, 5, 203}
	}
	for _, dc := range targets {
		t.Run(fmt.Sprintf("DC%d", dc), func(t *testing.T) {
			var controller LocalController
			p, err := controller.Start(nil, 1443)
			if err != nil {
				t.Fatal(err)
			}
			defer controller.Stop()
			conn := localConn(t, p)
			conn.SetDeadline(time.Now().Add(15 * time.Second))
			key, _ := p.key()
			h, tx, rx := fixtureInit(mtTarget{0xdddddddd, dc}, key)
			var pkt [44]byte
			binary.LittleEndian.PutUint32(pkt[:], 40)
			binary.LittleEndian.PutUint64(pkt[12:], uint64(time.Now().Unix())<<32)
			binary.LittleEndian.PutUint32(pkt[20:], 20)
			binary.LittleEndian.PutUint32(pkt[24:], 0xbe7e8ef1)
			var nonce [16]byte
			rand.Read(nonce[:])
			copy(pkt[28:], nonce[:])
			tx.XORKeyStream(pkt[:], pkt[:])
			if _, err := conn.Write(append(h[:], pkt[:]...)); err != nil {
				t.Fatal("test init failed")
			}
			var response [44]byte
			if _, err := io.ReadFull(conn, response[:]); err != nil {
				t.Fatal("no reply to transport check")
			}
			rx.XORKeyStream(response[:], response[:])
			if binary.LittleEndian.Uint32(response[24:]) != 0x05162463 || !bytes.Equal(response[28:], nonce[:]) {
				t.Fatal("unexpected transport reply")
			}
			deadline := time.Now().Add(time.Second)
			for !controller.Status().Used && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if !controller.Status().Used {
				t.Fatal("missing confirmed response status")
			}
			t.Log("verified Telegram response over", controller.Status().Transport)
		})
	}
}
