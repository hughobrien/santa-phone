package audio

import (
	"encoding/binary"
	"math"
)

// Upsampler8To16 performs stateful 2:1 upsampling from 8 kHz to 16 kHz
// 16-bit signed little-endian mono PCM using linear interpolation.
type Upsampler8To16 struct {
	hasPrev bool
	prev    int32
}

// Process upsamples 8 kHz PCM bytes into 16 kHz PCM bytes.
// Trailing odd bytes (if any) are ignored.
func (u *Upsampler8To16) Process(in []byte) []byte {
	n := len(in) / 2
	if n == 0 {
		return nil
	}
	out := make([]byte, n*4)
	for i := range n {
		cur := int32(int16(binary.LittleEndian.Uint16(in[i*2 : i*2+2])))
		var mid int32
		if !u.hasPrev {
			mid = cur
			u.hasPrev = true
		} else {
			mid = (u.prev + cur) / 2
		}
		binary.LittleEndian.PutUint16(out[i*4:i*4+2], uint16(int16(mid)))
		binary.LittleEndian.PutUint16(out[i*4+2:i*4+4], uint16(int16(cur)))
		u.prev = cur
	}
	return out
}

const (
	firTaps   = 21
	firHalf   = firTaps / 2
	firCutoff = 3400.0 / 24000.0 // < 4 kHz Nyquist for 8 kHz output
)

var firCoeffs = func() [firTaps]float64 {
	var c [firTaps]float64
	var sum float64
	for i := range firTaps {
		m := float64(i - firHalf)
		var sinc float64
		if m == 0 {
			sinc = 2 * firCutoff
		} else {
			sinc = math.Sin(2*math.Pi*firCutoff*m) / (math.Pi * m)
		}
		// Hamming window
		win := 0.54 - 0.46*math.Cos(2*math.Pi*float64(i)/float64(firTaps-1))
		c[i] = sinc * win
		sum += c[i]
	}
	for i := range firTaps {
		c[i] /= sum
	}
	return c
}()

// Downsampler24To8 performs stateful 3:1 low-pass FIR decimation from 24 kHz
// to 8 kHz 16-bit signed little-endian mono PCM.
type Downsampler24To8 struct {
	hist     [firTaps]float64
	pos      int
	phase    int
	carry    byte
	hasCarry bool
}

// Process downsamples 24 kHz PCM bytes into 8 kHz PCM bytes.
// Handles arbitrary chunk boundaries, including odd byte counts.
func (d *Downsampler24To8) Process(in []byte) []byte {
	if len(in) == 0 {
		return nil
	}
	data := in
	if d.hasCarry {
		buf := make([]byte, 1+len(in))
		buf[0] = d.carry
		copy(buf[1:], in)
		data = buf
		d.hasCarry = false
	}
	if len(data)%2 == 1 {
		d.carry = data[len(data)-1]
		d.hasCarry = true
		data = data[:len(data)-1]
	}
	n := len(data) / 2
	if n == 0 {
		return nil
	}
	out := make([]byte, 0, ((n+2)/3)*2)
	for i := range n {
		sample := float64(int16(binary.LittleEndian.Uint16(data[i*2 : i*2+2])))
		d.hist[d.pos] = sample
		d.pos++
		if d.pos == firTaps {
			d.pos = 0
		}
		if d.phase == 0 {
			var acc float64
			idx := d.pos // oldest sample in ring
			for k := range firTaps {
				acc += d.hist[idx] * firCoeffs[k]
				idx++
				if idx == firTaps {
					idx = 0
				}
			}
			out = binary.LittleEndian.AppendUint16(out, uint16(clampInt16(acc)))
		}
		d.phase++
		if d.phase == 3 {
			d.phase = 0
		}
	}
	return out
}

// Reset clears filter history (e.g. after an interruption flush).
func (d *Downsampler24To8) Reset() {
	d.hist = [firTaps]float64{}
	d.pos = 0
	d.phase = 0
	d.hasCarry = false
	d.carry = 0
}

func clampInt16(v float64) int16 {
	r := math.Round(v)
	if r > math.MaxInt16 {
		return math.MaxInt16
	}
	if r < math.MinInt16 {
		return math.MinInt16
	}
	return int16(r)
}
