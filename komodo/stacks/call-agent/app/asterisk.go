package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"strings"
	"sync"
	"time"
)

// Asterisk places calls over AMI and receives their audio over AudioSocket.
type Asterisk struct {
	AMIAddr, AMIUser, AMISecret string
	AdvertiseAddr               string // host:port Asterisk connects back to
	Endpoint                    string // PJSIP endpoint of the Telekom trunk

	mu      sync.Mutex
	waiting map[[16]byte]*phoneLeg
}

const frameSize = 320 // 20 ms of 8 kHz PCM16

const (
	asHangup = 0x00
	asUUID   = 0x01
	asDTMF   = 0x03
	asAudio  = 0x10
	asError  = 0xff
)

// Serve accepts AudioSocket connections until ln is closed.
func (a *Asterisk) Serve(ln net.Listener) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go a.handle(conn)
	}
}

func readFrame(r io.Reader) (byte, []byte, error) {
	var h [3]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, err
	}
	p := make([]byte, binary.BigEndian.Uint16(h[1:]))
	_, err := io.ReadFull(r, p)
	return h[0], p, err
}

func writeFrame(w io.Writer, kind byte, p []byte) error {
	b := make([]byte, 3, 3+len(p))
	b[0] = kind
	binary.BigEndian.PutUint16(b[1:], uint16(len(p)))
	_, err := w.Write(append(b, p...))
	return err
}

func (a *Asterisk) handle(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	r := bufio.NewReader(conn)
	kind, p, err := readFrame(r)
	if err != nil || kind != asUUID || len(p) != 16 {
		return
	}
	// Only a UUID we just dialed is accepted, and only once.
	a.mu.Lock()
	leg := a.waiting[[16]byte(p)]
	delete(a.waiting, [16]byte(p))
	a.mu.Unlock()
	if leg == nil {
		return
	}
	// The AudioSocket channel connects when Dial starts, before anyone picks
	// up: "answered" comes from AMI, and nothing is sent until then.
	_ = conn.SetReadDeadline(time.Time{})
	go func() {
		select {
		case <-leg.answered:
			leg.emit(LegEvent{Kind: LegAnswered})
			leg.pace(conn)
		case <-leg.done:
			conn.Close()
		}
	}()
	defer leg.emit(LegEvent{Kind: LegHangup})
	for {
		kind, p, err := readFrame(r)
		if err != nil {
			return
		}
		switch kind {
		case asAudio:
			leg.emit(LegEvent{Kind: LegAudio, Audio: p})
		case asDTMF:
			leg.emit(LegEvent{Kind: LegDTMF, Text: string(p)})
		case asHangup, asError:
			return
		}
	}
}

type ami struct {
	conn net.Conn
	r    *textproto.Reader
	wmu  sync.Mutex
}

func (a *Asterisk) connect(ctx context.Context) (*ami, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", a.AMIAddr)
	if err != nil {
		return nil, fmt.Errorf("asterisk: %w", err)
	}
	c := &ami{conn: conn, r: textproto.NewReader(bufio.NewReader(conn))}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	defer conn.SetDeadline(time.Time{})
	if _, err := c.r.ReadLine(); err != nil { // banner
		conn.Close()
		return nil, err
	}
	if err := c.send("Action", "Login", "Username", a.AMIUser, "Secret", a.AMISecret); err != nil {
		conn.Close()
		return nil, err
	}
	for {
		m, err := c.r.ReadMIMEHeader()
		if err != nil {
			conn.Close()
			return nil, err
		}
		switch m.Get("Response") {
		case "Success":
			return c, nil
		case "Error":
			conn.Close()
			return nil, errors.New("asterisk: AMI login failed")
		}
	}
}

// send writes one AMI action. Values never contain CR or LF: they would inject headers.
func (c *ami) send(kv ...string) error {
	var b strings.Builder
	for i := 0; i+1 < len(kv); i += 2 {
		if strings.ContainsAny(kv[i+1], "\r\n") {
			return errors.New("asterisk: newline in AMI value")
		}
		b.WriteString(kv[i] + ": " + kv[i+1] + "\r\n")
	}
	b.WriteString("\r\n")
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err := io.WriteString(c.conn, b.String())
	return err
}

// Registered reports whether the trunk is registered at the provider.
func (a *Asterisk) Registered(ctx context.Context) (bool, error) {
	c, err := a.connect(ctx)
	if err != nil {
		return false, err
	}
	defer c.conn.Close()
	_ = c.conn.SetDeadline(time.Now().Add(5 * time.Second))
	if err := c.send("Action", "PJSIPShowRegistrationsOutbound"); err != nil {
		return false, err
	}
	registered := false
	for {
		m, err := c.r.ReadMIMEHeader()
		if err != nil {
			return false, err
		}
		if m.Get("Event") == "OutboundRegistrationDetail" && m.Get("Status") == "Registered" {
			registered = true
		}
		if m.Get("Event") == "OutboundRegistrationDetailComplete" || m.Get("Response") == "Error" {
			return registered, nil
		}
	}
}

func newUUID() (raw [16]byte, text string) {
	_, _ = rand.Read(raw[:])
	raw[6] = raw[6]&0x0f | 0x40
	raw[8] = raw[8]&0x3f | 0x80
	return raw, fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:])
}

func (a *Asterisk) Dial(ctx context.Context, call *Call) (Leg, error) {
	number, err := NormalizeNumber(call.Number) // last line of defence before dialing
	if err != nil {
		return nil, err
	}
	c, err := a.connect(ctx)
	if err != nil {
		return nil, err
	}
	raw, id := newUUID()
	leg := &phoneLeg{a: a, ami: c, id: id, raw: raw, events: make(chan LegEvent, 256), answered: make(chan struct{}), done: make(chan struct{})}
	a.mu.Lock()
	if a.waiting == nil {
		a.waiting = map[[16]byte]*phoneLeg{}
	}
	a.waiting[raw] = leg
	a.mu.Unlock()
	err = c.send("Action", "Originate", "ActionID", id, "ChannelId", id,
		"Channel", "PJSIP/"+number+"@"+a.Endpoint,
		// Dial bridges the call to an AudioSocket channel. The AudioSocket
		// dialplan application would not do: it swallows queued DTMF.
		// c(slin): without it the channel takes the trunk's codec and passes raw
		// A-law to us, while the protocol's audio is PCM16.
		"Application", "Dial", "Data", "AudioSocket/"+a.AdvertiseAddr+"/"+id+"/c(slin)",
		"Timeout", "45000", "Async", "true")
	if err != nil {
		leg.Hangup()
		return nil, err
	}
	go leg.watch()
	return leg, nil
}

type phoneLeg struct {
	a      *Asterisk
	ami    *ami
	id     string
	raw    [16]byte
	events chan LegEvent
	done   chan struct{}
	once   sync.Once
	// answered is closed by watch, once.
	answered chan struct{}
	isUp     bool

	mu      sync.Mutex
	channel string
	peer    string // the AudioSocket channel bridged to it
	queue   []byte
}

func (l *phoneLeg) Events() <-chan LegEvent { return l.events }

func (l *phoneLeg) emit(e LegEvent) {
	select {
	case l.events <- e:
	case <-l.done:
	}
}

func (l *phoneLeg) watch() {
	for {
		m, err := l.ami.r.ReadMIMEHeader()
		if err != nil {
			l.emit(LegEvent{Kind: LegHangup, Text: "lost connection to Asterisk"})
			return
		}
		if m.Get("Uniqueid") == l.id && m.Get("Channel") != "" {
			l.mu.Lock()
			l.channel = m.Get("Channel")
			l.mu.Unlock()
		}
		switch m.Get("Event") {
		case "Newstate":
			if m.Get("Uniqueid") == l.id && m.Get("Channelstatedesc") == "Ringing" {
				l.emit(LegEvent{Kind: LegRinging})
			}
		case "DialEnd": // the Dial application connecting to AudioSocket
			if m.Get("Uniqueid") == l.id && m.Get("Dialstatus") == "ANSWER" {
				l.mu.Lock()
				l.peer = m.Get("Destchannel")
				l.mu.Unlock()
				l.up()
			}
		case "OriginateResponse":
			if m.Get("Actionid") == l.id && m.Get("Response") != "Success" {
				l.emit(LegEvent{Kind: LegHangup, Text: "not answered or rejected (reason " + m.Get("Reason") + ")"})
				return
			}
		case "Hangup":
			if m.Get("Uniqueid") == l.id {
				l.emit(LegEvent{Kind: LegHangup, Text: m.Get("Cause-Txt")})
				return
			}
		}
	}
}

func (l *phoneLeg) up() {
	if !l.isUp {
		l.isUp = true
		close(l.answered)
	}
}

// pace sends queued audio in real time, and silence in between.
func (l *phoneLeg) pace(conn net.Conn) {
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-l.done:
			_ = writeFrame(conn, asHangup, nil)
			conn.Close()
			return
		case <-tick.C:
			frame := make([]byte, frameSize)
			l.mu.Lock()
			n := copy(frame, l.queue)
			l.queue = l.queue[n:]
			l.mu.Unlock()
			_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			if writeFrame(conn, asAudio, frame) != nil {
				return
			}
		}
	}
}

func (l *phoneLeg) Play(pcm []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.queue) < 60*8000*2 { // never buffer more than a minute
		l.queue = append(l.queue, pcm...)
	}
}

func (l *phoneLeg) Flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.queue = nil
}

// SendDTMF makes Asterisk act as if the AudioSocket side had pressed the keys,
// so the bridge sends them to the phone network.
func (l *phoneLeg) SendDTMF(digits string) error {
	l.mu.Lock()
	peer := l.peer
	l.mu.Unlock()
	if peer == "" {
		return errors.New("not connected yet")
	}
	for _, d := range digits {
		if err := l.ami.send("Action", "PlayDTMF", "Channel", peer, "Digit", string(d), "Duration", "200", "Receive", "true"); err != nil {
			return err
		}
		time.Sleep(300 * time.Millisecond)
	}
	return nil
}

func (l *phoneLeg) Hangup() {
	l.once.Do(func() {
		l.a.mu.Lock()
		delete(l.a.waiting, l.raw)
		l.a.mu.Unlock()
		l.mu.Lock()
		ch := l.channel
		l.mu.Unlock()
		if ch == "" {
			// Still dialing and no event named the channel yet: match it by its unique id.
			ch = l.id
		}
		_ = l.ami.send("Action", "Hangup", "Channel", ch)
		close(l.done)
		time.AfterFunc(time.Second, func() { l.ami.conn.Close() })
	})
}
