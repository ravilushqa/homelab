package main

import (
	"bufio"
	"context"
	"encoding/hex"
	"net"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

// A fake Asterisk: it accepts the AMI login and Originate, then connects back
// over AudioSocket as the dialplan application would.
func TestAsteriskDialAudioDTMF(t *testing.T) {
	amiLn, _ := net.Listen("tcp", "127.0.0.1:0")
	audioLn, _ := net.Listen("tcp", "127.0.0.1:0")
	defer amiLn.Close()
	defer audioLn.Close()
	actions := make(chan textproto.MIMEHeader, 16)
	go func() {
		conn, err := amiLn.Accept()
		if err != nil {
			return
		}
		r := textproto.NewReader(bufio.NewReader(conn))
		conn.Write([]byte("Asterisk Call Manager/9.0\r\n"))
		for {
			m, err := r.ReadMIMEHeader()
			if err != nil {
				return
			}
			switch m.Get("Action") {
			case "Login":
				conn.Write([]byte("Response: Success\r\n\r\n"))
			case "Originate":
				actions <- m
				id := m.Get("Channelid")
				conn.Write([]byte("Event: Newstate\r\nUniqueid: " + id + "\r\nChannel: PJSIP/telekom-1\r\nChannelStateDesc: Ringing\r\n\r\n"))
				conn.Write([]byte("Event: DialEnd\r\nUniqueid: " + id + "\r\nChannel: PJSIP/telekom-1\r\nDestChannel: AudioSocket/x\r\nDialStatus: ANSWER\r\n\r\n"))
			default:
				actions <- m
			}
		}
	}()
	a := &Asterisk{AMIAddr: amiLn.Addr().String(), AMIUser: "u", AMISecret: "s", AdvertiseAddr: audioLn.Addr().String(), Endpoint: "telekom"}
	go a.Serve(audioLn)

	leg, err := a.Dial(context.Background(), &Call{Number: "030 1234567"})
	if err != nil {
		t.Fatal(err)
	}
	next := func() textproto.MIMEHeader {
		select {
		case m := <-actions:
			return m
		case <-time.After(3 * time.Second):
			t.Fatal("no AMI action")
			return nil
		}
	}
	o := next()
	if o.Get("Channel") != "PJSIP/+49301234567@telekom" || o.Get("Application") != "Dial" || !strings.HasPrefix(o.Get("Data"), "AudioSocket/") || !strings.HasSuffix(o.Get("Data"), "/c(slin)") {
		t.Fatalf("originate: %v", o)
	}
	event := func(kind LegEventKind) LegEvent {
		for {
			select {
			case e := <-leg.Events():
				if e.Kind == kind {
					return e
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("no event %d", kind)
			}
		}
	}
	event(LegRinging)

	conn, err := net.Dial("tcp", audioLn.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	id, _ := hex.DecodeString(strings.ReplaceAll(o.Get("Channelid"), "-", ""))
	writeFrame(conn, asUUID, id)
	event(LegAnswered)
	writeFrame(conn, asAudio, make([]byte, frameSize))
	writeFrame(conn, asDTMF, []byte("5"))
	event(LegAudio)
	if e := event(LegDTMF); e.Text != "5" {
		t.Fatalf("dtmf %q", e.Text)
	}
	loud := make([]byte, frameSize)
	for i := range loud {
		loud[i] = 7
	}
	leg.Play(loud)
	r := bufio.NewReader(conn)
	for range 50 {
		kind, p, err := readFrame(r)
		if err != nil {
			t.Fatal(err)
		}
		if kind == asAudio && p[0] == 7 {
			break
		}
	}
	if err := leg.SendDTMF("1"); err != nil {
		t.Fatal(err)
	}
	if m := next(); m.Get("Action") != "PlayDTMF" || m.Get("Channel") != "AudioSocket/x" || m.Get("Receive") != "true" {
		t.Fatalf("dtmf action: %v", m)
	}
	leg.Hangup()
	if m := next(); m.Get("Action") != "Hangup" {
		t.Fatalf("hangup: %v", m)
	}
}

func TestAMIRejectsHeaderInjectionAndBlockedNumbers(t *testing.T) {
	if err := (&ami{}).send("Action", "x\r\nAction: Originate"); err == nil {
		t.Fatal("newline accepted")
	}
	if _, err := (&Asterisk{}).Dial(context.Background(), &Call{Number: "112"}); err == nil {
		t.Fatal("emergency number dialed")
	}
}
