package main

import (
	"encoding/binary"
	"math"
)

// Downsampler converts PCM16 24 kHz to 8 kHz with a windowed-sinc low-pass filter.
type Downsampler struct {
	hist  []float64
	phase int
}

var lowpass = func() [31]float64 {
	var h [31]float64
	const fc = 3600.0 / 24000.0
	sum := 0.0
	for i := range h {
		n := float64(i - len(h)/2)
		v := 2 * fc
		if n != 0 {
			v = math.Sin(2*math.Pi*fc*n) / (math.Pi * n)
		}
		v *= 0.54 - 0.46*math.Cos(2*math.Pi*float64(i)/float64(len(h)-1))
		h[i] = v
		sum += v
	}
	for i := range h {
		h[i] /= sum
	}
	return h
}()

func (d *Downsampler) Write(pcm []byte) []byte {
	out := make([]byte, 0, len(pcm)/3+2)
	for i := 0; i+1 < len(pcm); i += 2 {
		d.hist = append(d.hist, float64(int16(binary.LittleEndian.Uint16(pcm[i:]))))
		if len(d.hist) < len(lowpass) {
			continue
		}
		if d.phase == 0 {
			v := 0.0
			for j, h := range lowpass {
				v += h * d.hist[j]
			}
			out = binary.LittleEndian.AppendUint16(out, uint16(int16(max(-32768, min(32767, v)))))
		}
		d.phase = (d.phase + 1) % 3
		d.hist = d.hist[1:]
	}
	return out
}
