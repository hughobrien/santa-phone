package audio

import (
	"encoding/binary"
	"math"
	"testing"
)

func makeSinePCM(sampleRate int, freqHz float64, amp float64, samples int) []byte {
	out := make([]byte, samples*2)
	for i := range samples {
		v := amp * math.Sin(2*math.Pi*freqHz*float64(i)/float64(sampleRate))
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(clampInt16(v)))
	}
	return out
}

func rmsPCM(pcm []byte) float64 {
	n := len(pcm) / 2
	if n == 0 {
		return 0
	}
	var sum float64
	for i := range n {
		s := float64(int16(binary.LittleEndian.Uint16(pcm[i*2 : i*2+2])))
		sum += s * s
	}
	return math.Sqrt(sum / float64(n))
}

func TestUpsampler8To16(t *testing.T) {
	in := make([]byte, 6)
	binary.LittleEndian.PutUint16(in[0:2], uint16(int16(100)))
	binary.LittleEndian.PutUint16(in[2:4], uint16(int16(200)))
	binary.LittleEndian.PutUint16(in[4:6], uint16(int16(400)))

	var u Upsampler8To16
	// Split across two calls to test boundary continuity.
	out := append(u.Process(in[:2]), u.Process(in[2:])...)
	want := []int16{100, 100, 150, 200, 300, 400}
	if len(out) != len(want)*2 {
		t.Fatalf("len(out) = %d, want %d", len(out), len(want)*2)
	}
	for i, w := range want {
		got := int16(binary.LittleEndian.Uint16(out[i*2 : i*2+2]))
		if got != w {
			t.Fatalf("sample[%d] = %d, want %d", i, got, w)
		}
	}
}

func TestDownsampler24To8PassbandAndStopband(t *testing.T) {
	// 1 kHz sine should pass through with near-unity gain.
	passIn := makeSinePCM(24000, 1000, 10000, 2400) // 100 ms
	var dPass Downsampler24To8
	passOut := dPass.Process(passIn)
	// Skip initial transient (first 20 output samples).
	inRMS := rmsPCM(passIn[120:])
	outRMS := rmsPCM(passOut[40:])
	gain := outRMS / inRMS
	if gain < 0.90 || gain > 1.05 {
		t.Fatalf("1 kHz passband gain = %.3f, want ~1.0", gain)
	}

	// 9 kHz sine (well above 4 kHz Nyquist) should be strongly attenuated.
	stopIn := makeSinePCM(24000, 9000, 10000, 2400)
	var dStop Downsampler24To8
	stopOut := dStop.Process(stopIn)
	stopGain := rmsPCM(stopOut[40:]) / rmsPCM(stopIn[120:])
	if stopGain > 0.05 {
		t.Fatalf("9 kHz stopband gain = %.3f, want < 0.05", stopGain)
	}
}

func TestDownsampler24To8ChunkInvariance(t *testing.T) {
	in := makeSinePCM(24000, 800, 12000, 900)
	var dWhole, dChunked Downsampler24To8
	whole := dWhole.Process(in)

	var chunked []byte
	// Feed odd-sized chunks to test carry-byte and phase continuity.
	for i := 0; i < len(in); i += 17 {
		end := min(i+17, len(in))
		chunked = append(chunked, dChunked.Process(in[i:end])...)
	}
	if len(whole) != len(chunked) {
		t.Fatalf("chunked len = %d, whole len = %d", len(chunked), len(whole))
	}
	for i := range whole {
		if whole[i] != chunked[i] {
			t.Fatalf("byte %d differs: chunked=%d whole=%d", i, chunked[i], whole[i])
		}
	}
}

func TestFrameQueueCapAndClear(t *testing.T) {
	q := NewFrameQueue(640) // 2 frames max
	q.Push(make([]byte, 320))
	q.Push(make([]byte, 640)) // exceeds 640, drops oldest 320
	if q.Len() != 640 {
		t.Fatalf("Len() = %d, want 640", q.Len())
	}
	frame := make([]byte, 320)
	if !q.PopFrame(frame) {
		t.Fatalf("expected PopFrame true")
	}
	if q.Len() != 320 {
		t.Fatalf("Len() after pop = %d, want 320", q.Len())
	}
	q.Clear()
	if q.Len() != 0 {
		t.Fatalf("Len() after clear = %d, want 0", q.Len())
	}
	if q.PopFrame(frame) {
		t.Fatalf("expected PopFrame false on empty queue")
	}
}
