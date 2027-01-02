//go:build integration

package main

import (
	"context"
	"encoding/binary"
	"net"
	"os"
	"testing"
	"time"
)

func TestIntegrationRegisterAndCall(t *testing.T) {
	a := &Asterisk{AMIAddr: os.Getenv("ASTERISK_AMI"), AMIUser: "call-agent", AMISecret: "test-ami",
		AdvertiseAddr: os.Getenv("AUDIOSOCKET_ADVERTISE"), Endpoint: "telekom"}
	ln, err := net.Listen("tcp", ":9092")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go a.Serve(ln)

	registered := false
	for range 60 {
		if ok, _ := a.Registered(context.Background()); ok {
			registered = true
			break
		}
		time.Sleep(time.Second)
	}
	if !registered {
		t.Fatal("trunk did not register")
	}
	t.Log("registered over TLS")

	leg, err := a.Dial(context.Background(), &Call{Number: "030 1234567"})
	if err != nil {
		t.Fatal(err)
	}
	defer leg.Hangup()
	tone := make([]byte, 8000) // half a second
	for i := 0; i < len(tone); i += 2 {
		v := int16(8000)
		if (i/16)%2 == 0 {
			v = -8000
		}
		binary.LittleEndian.PutUint16(tone[i:], uint16(v))
	}
	answered := false
	var speak <-chan time.Time
	deadline := time.After(30 * time.Second)
	for {
		select {
		case e := <-leg.Events():
			switch e.Kind {
			case LegAnswered:
				answered = true
				time.Sleep(time.Second)
				if err := leg.SendDTMF("1"); err != nil {
					t.Fatal(err)
				}
				speak = time.After(2 * time.Second)
			case LegAudio:
				// The square wave must come back as PCM16 samples near ±8000. Loudness
				// alone is not enough: A-law bytes read as PCM16 are loud too.
				if len(e.Audio) != frameSize {
					t.Fatalf("frame of %d bytes, want %d of PCM16 8 kHz", len(e.Audio), frameSize)
				}
				good := 0
				for i := 0; i+1 < len(e.Audio); i += 2 {
					v := int(int16(binary.LittleEndian.Uint16(e.Audio[i:])))
					if max(v, -v) > 7000 && max(v, -v) < 9000 {
						good++
					}
				}
				if good > frameSize/4 { // more than half of the samples
					t.Log("our audio came back from the callee")
					return
				}
			case LegHangup:
				t.Fatalf("hung up: %s (answered=%v)", e.Text, answered)
			}
		case <-speak:
			leg.Play(tone)
		case <-deadline:
			t.Fatalf("no echo, answered=%v", answered)
		}
	}
}
