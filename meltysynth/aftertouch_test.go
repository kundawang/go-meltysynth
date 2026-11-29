package meltysynth

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

// The tests in this file build a tiny, fully loadable SoundFont in memory so
// that the aftertouch behavior can be verified without an external .sf2 file.

func atChunk(id string, payload []byte) []byte {
	var b bytes.Buffer
	b.WriteString(id)
	_ = binary.Write(&b, binary.LittleEndian, int32(len(payload)))
	b.Write(payload)
	if len(payload)%2 == 1 {
		b.WriteByte(0) // RIFF word alignment pad
	}
	return b.Bytes()
}

func atList(listType string, chunks ...[]byte) []byte {
	var body bytes.Buffer
	body.WriteString(listType)
	for _, c := range chunks {
		body.Write(c)
	}
	var out bytes.Buffer
	out.WriteString("LIST")
	_ = binary.Write(&out, binary.LittleEndian, int32(body.Len()))
	out.Write(body.Bytes())
	return out.Bytes()
}

// atSF2 builds a one-preset, one-instrument, one-sample SoundFont. The sample
// is a looping sine wave at middle C with a flat volume envelope, so the
// rendered amplitude is directly proportional to the voice mix gain.
func atSF2() []byte {
	const sampleRate = 44100
	const length = 2048

	samples := make([]int16, length+1)
	for i := 0; i < length; i++ {
		samples[i] = int16(12000 * math.Sin(2*math.Pi*float64(i)/64))
	}
	samples[length] = samples[0]

	smpl := make([]byte, 2*len(samples))
	for i, v := range samples {
		binary.LittleEndian.PutUint16(smpl[2*i:], uint16(v))
	}

	version := make([]byte, 4)
	binary.LittleEndian.PutUint16(version[0:], 2)
	binary.LittleEndian.PutUint16(version[2:], 1)

	// phdr: one preset + terminator.
	var phdr [38]byte
	copy(phdr[0:20], "Piano")
	phdrTerm := make([]byte, 38)
	binary.LittleEndian.PutUint16(phdrTerm[24:], 1)

	// pbag: one zone + terminator (both point at pgen index 1).
	pbag := make([]byte, 8)
	binary.LittleEndian.PutUint16(pbag[4:], 1)

	// pgen: Instrument(41) = 0 + terminator.
	pgen := make([]byte, 8)
	binary.LittleEndian.PutUint16(pgen[0:], gen_Instrument)

	var inst [22]byte
	copy(inst[0:20], "Inst")
	instTerm := make([]byte, 22)
	binary.LittleEndian.PutUint16(instTerm[20:], 1)

	ibag := make([]byte, 8)
	binary.LittleEndian.PutUint16(ibag[4:], 1)

	// igen: SampleID(53) = 0 and SampleModes(54) = continuous loop, followed
	// by the terminator.
	igen := make([]byte, 12)
	binary.LittleEndian.PutUint16(igen[0:], gen_SampleID)
	binary.LittleEndian.PutUint16(igen[4:], gen_SampleModes)
	binary.LittleEndian.PutUint16(igen[6:], uint16(loop_Continuous))

	// shdr: one sample + terminator.
	var sh [46]byte
	copy(sh[0:20], "Wave")
	binary.LittleEndian.PutUint32(sh[20:], 0)
	binary.LittleEndian.PutUint32(sh[24:], length)
	binary.LittleEndian.PutUint32(sh[28:], 0)
	binary.LittleEndian.PutUint32(sh[32:], length)
	binary.LittleEndian.PutUint32(sh[36:], sampleRate)
	sh[40] = 60 // original pitch / root key
	binary.LittleEndian.PutUint16(sh[44:], 1)

	pdta := atList("pdta",
		atChunk("phdr", append(phdr[:], phdrTerm...)),
		atChunk("pbag", pbag),
		atChunk("pgen", pgen),
		atChunk("inst", append(inst[:], instTerm...)),
		atChunk("ibag", ibag),
		atChunk("igen", igen),
		atChunk("shdr", append(sh[:], make([]byte, 46)...)))

	var riffBody bytes.Buffer
	riffBody.Write(atList("INFO", atChunk("ifil", version)))
	riffBody.Write(atList("sdta", atChunk("smpl", smpl)))
	riffBody.Write(pdta)

	var riff bytes.Buffer
	riff.WriteString("RIFF")
	_ = binary.Write(&riff, binary.LittleEndian, int32(4+riffBody.Len()))
	riff.WriteString("sfbk")
	riff.Write(riffBody.Bytes())
	return riff.Bytes()
}

func atNewSettings() *SynthesizerSettings {
	settings := NewSynthesizerSettings(44100)
	settings.EnableReverbAndChorus = false
	return settings
}

func atNewSynth(t *testing.T, mutate func(*SynthesizerSettings)) *Synthesizer {
	t.Helper()
	sf, err := NewSoundFont(bytes.NewReader(atSF2()))
	if err != nil {
		t.Fatalf("NewSoundFont: %v", err)
	}
	settings := atNewSettings()
	if mutate != nil {
		mutate(settings)
	}
	synth, err := NewSynthesizer(sf, settings)
	if err != nil {
		t.Fatalf("NewSynthesizer: %v", err)
	}
	return synth
}

func atEnable(settings *SynthesizerSettings) {
	settings.EnableAftertouch = true
}

// atGain is the expected gain for the default sensitivity.
func atGain(pressure int32) float64 {
	return math.Pow(10, float64(synth_DefaultAftertouchSensitivity)*float64(pressure)/127/20)
}

// atRender renders a chunk of audio and returns left and right.
func atRender(synth *Synthesizer, length int) ([]float32, []float32) {
	left := make([]float32, length)
	right := make([]float32, length)
	synth.Render(left, right)
	return left, right
}

func atPeak(data []float32) float64 {
	var peak float64
	for _, v := range data {
		if a := math.Abs(float64(v)); a > peak {
			peak = a
		}
	}
	return peak
}

func atMaxDiff(a, b []float32) float64 {
	var m float64
	for i := range a {
		if d := math.Abs(float64(a[i] - b[i])); d > m {
			m = d
		}
	}
	return m
}

// atRenderSustained renders one block of silence first, so that the volume
// envelope and the previous mix gain are in a steady state, then returns the
// peak of a second block.
func atRenderSustained(t *testing.T, synth *Synthesizer) float64 {
	t.Helper()
	atRender(synth, 64)
	left, _ := atRender(synth, 64)
	return atPeak(left)
}

func TestAftertouchDisabledByDefault(t *testing.T) {
	settings := NewSynthesizerSettings(44100)
	if settings.EnableAftertouch {
		t.Fatal("aftertouch must be disabled by default")
	}

	synth := atNewSynth(t, nil)
	if synth.IsAftertouchEnabled() {
		t.Fatal("synthesizer aftertouch must be disabled by default")
	}

	synth.NoteOn(0, 60, 100)
	plain := atRenderSustained(t, synth)

	ref := atNewSynth(t, nil)
	ref.NoteOn(0, 60, 100)
	ref.PolyphonicKeyPressure(0, 60, 127)
	ref.ChannelPressure(0, 127)
	withPressure := atRenderSustained(t, ref)

	if plain != withPressure {
		t.Fatalf("disabled aftertouch must not change output: %v vs %v", plain, withPressure)
	}
}

// Requirement 3: hold C and E, send polyphonic aftertouch to C only, then send
// channel aftertouch, and check the two stages independently. The gain is read
// directly per voice (KeyAftertouchGain), and the audible effect is confirmed
// by rendering one key alone in a second synthesizer in lockstep.
func TestAftertouchPolyphonicThenChannel(t *testing.T) {
	synth := atNewSynth(t, atEnable)
	synth.NoteOn(0, 60, 100) // C4
	synth.NoteOn(0, 64, 100) // E4

	if c := synth.ActiveVoiceCount(); c != 2 {
		t.Fatalf("expected 2 active voices, got %d", c)
	}

	// Stage 1: polyphonic pressure on C only.
	synth.PolyphonicKeyPressure(0, 60, 127)
	atRender(synth, 64)

	if g := synth.KeyAftertouchGain(0, 60); math.Abs(float64(g)-atGain(127)) > 1e-4 {
		t.Fatalf("C gain after polyphonic pressure = %v, want 2", g)
	}
	if g := synth.KeyAftertouchGain(0, 64); math.Abs(float64(g-1)) > 1e-4 {
		t.Fatalf("E gain after polyphonic pressure = %v, want 1", g)
	}

	// Stage 2: channel pressure now boosts both voices.
	synth.ChannelPressure(0, 127)
	atRender(synth, 64)

	if g := synth.KeyAftertouchGain(0, 60); math.Abs(float64(g)-atGain(127)*atGain(127)) > 1e-4 {
		t.Fatalf("C gain after channel pressure = %v, want 4", g)
	}
	if g := synth.KeyAftertouchGain(0, 64); math.Abs(float64(g)-atGain(127)) > 1e-4 {
		t.Fatalf("E gain after channel pressure = %v, want 2", g)
	}

	// A fresh note on the same channel inherits only the channel pressure.
	synth.NoteOn(0, 67, 100)
	atRender(synth, 64)
	if g := synth.KeyAftertouchGain(0, 67); math.Abs(float64(g)-atGain(127)) > 1e-4 {
		t.Fatalf("new G note gain = %v, want 2", g)
	}

	// The audible effect: render C alone with and without pressure.
	base := atNewSynth(t, atEnable)
	base.NoteOn(0, 60, 100)
	basePeak := atRenderSustained(t, base)

	boosted := atNewSynth(t, atEnable)
	boosted.NoteOn(0, 60, 100)
	boosted.PolyphonicKeyPressure(0, 60, 127)
	boosted.ChannelPressure(0, 127)
	boostedPeak := atRenderSustained(t, boosted)

	if ratio := boostedPeak / basePeak; math.Abs(ratio-atGain(127)*atGain(127)) > 0.01 {
		t.Fatalf("C amplitude ratio = %v, want ~4", ratio)
	}

	// And E alone must be unaffected by a C only polyphonic message.
	baseE := atNewSynth(t, atEnable)
	baseE.NoteOn(0, 64, 100)
	baseEPeak := atRenderSustained(t, baseE)

	polyC := atNewSynth(t, atEnable)
	polyC.NoteOn(0, 64, 100)
	polyC.PolyphonicKeyPressure(0, 60, 127)
	polyCPeak := atRenderSustained(t, polyC)

	if baseEPeak != polyCPeak {
		t.Fatalf("C only pressure changed E: %v vs %v", baseEPeak, polyCPeak)
	}
}

func TestAftertouchGainMapping(t *testing.T) {
	synth := atNewSynth(t, atEnable)
	synth.NoteOn(0, 60, 100)

	wantGain := func(pressure int32) float64 {
		return math.Pow(10, 6*float64(pressure)/127/20)
	}

	synth.PolyphonicKeyPressure(0, 60, 0)
	atRender(synth, 64)
	if g := synth.KeyAftertouchGain(0, 60); math.Abs(float64(g-1)) > 1e-6 {
		t.Fatalf("pressure 0 gain = %v, want 1", g)
	}

	synth.PolyphonicKeyPressure(0, 60, 127)
	atRender(synth, 64)
	if g := synth.KeyAftertouchGain(0, 60); math.Abs(float64(g)-wantGain(127)) > 1e-4 {
		t.Fatalf("pressure 127 gain = %v, want %v", g, wantGain(127))
	}

	// Out-of-range pressure values are clamped, never extrapolated.
	synth.PolyphonicKeyPressure(0, 60, 999)
	atRender(synth, 64)
	if g := synth.KeyAftertouchGain(0, 60); math.Abs(float64(g)-wantGain(127)) > 1e-4 {
		t.Fatalf("pressure 999 gain = %v, want %v", g, wantGain(127))
	}

	synth.PolyphonicKeyPressure(0, 60, -5)
	atRender(synth, 64)
	if g := synth.KeyAftertouchGain(0, 60); math.Abs(float64(g-1)) > 1e-4 {
		t.Fatalf("negative pressure gain = %v, want 1", g)
	}

	synth.ChannelPressure(0, 127)
	synth.PolyphonicKeyPressure(0, 60, 127)
	atRender(synth, 64)
	if g := synth.KeyAftertouchGain(0, 60); g > aftertouch_MaxGain+1e-6 {
		t.Fatalf("combined gain %v exceeds the cap %v", g, aftertouch_MaxGain)
	}
}

func TestAftertouchAppliesToNewNotes(t *testing.T) {
	synth := atNewSynth(t, atEnable)
	synth.ChannelPressure(0, 127)

	// No note yet: the pressure is stored and applied to the next note.
	if g := synth.ChannelAftertouchGain(0, 60); math.Abs(float64(g)-atGain(127)) > 1e-4 {
		t.Fatalf("pending channel gain = %v, want 2", g)
	}
	if g := synth.KeyAftertouchGain(0, 60); g != 0 {
		t.Fatalf("no sounding voice should report gain 0, got %v", g)
	}

	synth.NoteOn(0, 60, 100)
	atRender(synth, 64)

	if g := synth.KeyAftertouchGain(0, 60); math.Abs(float64(g)-atGain(127)) > 1e-4 {
		t.Fatalf("new note gain = %v, want 2", g)
	}
}

func TestAftertouchCrossChannelIsolation(t *testing.T) {
	synth := atNewSynth(t, atEnable)
	synth.NoteOn(0, 60, 100)
	synth.NoteOn(1, 60, 100)

	synth.PolyphonicKeyPressure(0, 60, 127)
	synth.ChannelPressure(0, 127)
	atRender(synth, 64)

	if g := synth.KeyAftertouchGain(0, 60); math.Abs(float64(g)-atGain(127)*atGain(127)) > 1e-4 {
		t.Fatalf("channel 0 gain = %v, want 4", g)
	}
	if g := synth.KeyAftertouchGain(1, 60); math.Abs(float64(g-1)) > 1e-4 {
		t.Fatalf("channel 1 gain = %v, want 1", g)
	}

	// An invalid channel must be ignored without panicking.
	synth.ChannelPressure(-1, 127)
	synth.ChannelPressure(16, 127)
	synth.PolyphonicKeyPressure(16, 60, 127)
}

func TestAftertouchResetControllers(t *testing.T) {
	synth := atNewSynth(t, atEnable)
	synth.NoteOn(0, 60, 100)

	synth.PolyphonicKeyPressure(0, 60, 127)
	synth.ChannelPressure(0, 127)
	atRender(synth, 64)
	if g := synth.KeyAftertouchGain(0, 60); g <= 1 {
		t.Fatalf("expected boosted gain before reset, got %v", g)
	}

	synth.ResetAllControllersChannel(0)
	atRender(synth, 64)
	if g := synth.KeyAftertouchGain(0, 60); math.Abs(float64(g-1)) > 1e-6 {
		t.Fatalf("gain after reset all controllers = %v, want 1", g)
	}

	// The reset must also affect notes started afterwards.
	synth.PolyphonicKeyPressure(0, 62, 127)
	synth.ChannelPressure(0, 127)
	synth.ResetAllControllers()
	synth.NoteOn(0, 62, 100)
	atRender(synth, 64)
	if g := synth.KeyAftertouchGain(0, 62); math.Abs(float64(g-1)) > 1e-6 {
		t.Fatalf("new note after global reset gain = %v, want 1", g)
	}

	// A full Reset must forget the pressure too.
	synth.PolyphonicKeyPressure(0, 60, 127)
	synth.ChannelPressure(0, 127)
	synth.Reset()
	synth.NoteOn(0, 60, 100)
	atRender(synth, 64)
	if g := synth.KeyAftertouchGain(0, 60); math.Abs(float64(g-1)) > 1e-6 {
		t.Fatalf("new note after Reset gain = %v, want 1", g)
	}
}

func TestAftertouchNoteOffAndRepeat(t *testing.T) {
	synth := atNewSynth(t, atEnable)
	synth.NoteOn(0, 60, 100)
	synth.PolyphonicKeyPressure(0, 60, 127)
	atRender(synth, 64)

	// Repeating the same key with the same pressure must not change the gain.
	g1 := synth.KeyAftertouchGain(0, 60)
	synth.PolyphonicKeyPressure(0, 60, 127)
	atRender(synth, 64)
	if g2 := synth.KeyAftertouchGain(0, 60); g1 != g2 {
		t.Fatalf("repeated pressure changed gain: %v vs %v", g1, g2)
	}

	// A second note on the same key starts with the same pressure applied.
	synth.NoteOn(0, 60, 100)
	atRender(synth, 64)
	if g := synth.KeyAftertouchGain(0, 60); math.Abs(float64(g-g1)) > 1e-6 {
		t.Fatalf("repeated note gain = %v, want %v", g, g1)
	}

	// Note off frees the voice; the pressure remains for the next note.
	synth.NoteOff(0, 60)
	for i := 0; i < 100; i++ {
		atRender(synth, 128)
	}
	if c := synth.ActiveVoiceCount(); c != 0 {
		t.Fatalf("voices still active after note off: %d", c)
	}
	if g := synth.KeyAftertouchGain(0, 60); g != 0 {
		t.Fatalf("released key should report no voice, got gain %v", g)
	}

	// The stored pressure is kept, so a new note on the key is still boosted.
	synth.NoteOn(0, 60, 100)
	atRender(synth, 64)
	if g := synth.KeyAftertouchGain(0, 60); g <= 1 {
		t.Fatalf("new note should reuse the key pressure, got %v", g)
	}
}

func TestAftertouchBlockBoundarySmoothness(t *testing.T) {
	synth := atNewSynth(t, atEnable)
	synth.NoteOn(0, 60, 100)
	atRender(synth, 64)

	// Change the pressure right before a block is rendered.
	synth.PolyphonicKeyPressure(0, 60, 127)
	left, _ := atRender(synth, 64)

	// The interpolated gain means the first sample cannot jump by the full
	// doubling; it must stay close to the previous block level.
	prevSynth := atNewSynth(t, atEnable)
	prevSynth.NoteOn(0, 60, 100)
	atRender(prevSynth, 64)
	prevLeft, _ := atRender(prevSynth, 64)

	blockStartDiff := math.Abs(float64(left[0] - prevLeft[0]))
	blockEndDiff := math.Abs(float64(left[len(left)-1] - prevLeft[len(prevLeft)-1]))
	if blockStartDiff > blockEndDiff {
		t.Fatalf("gain change was not smoothed: start diff %v > end diff %v", blockStartDiff, blockEndDiff)
	}
}

func TestAftertouchUsesData1ForChannelPressureMessage(t *testing.T) {
	synth := atNewSynth(t, atEnable)
	synth.NoteOn(0, 60, 100)

	synth.ProcessMidiMessage(0, 0xD0, 127, 0)
	atRender(synth, 64)
	if g := synth.KeyAftertouchGain(0, 60); math.Abs(float64(g)-atGain(127)) > 1e-4 {
		t.Fatalf("0xD0 data1 gain = %v, want 2", g)
	}

	synth.ProcessMidiMessage(0, 0xA0, 60, 127)
	atRender(synth, 64)
	if g := synth.KeyAftertouchGain(0, 60); math.Abs(float64(g)-atGain(127)*atGain(127)) > 1e-4 {
		t.Fatalf("0xA0 gain = %v, want 4", g)
	}
}

func TestAftertouchInitialSilencePreserved(t *testing.T) {
	// Without pressure, enabling aftertouch must not alter the output at all.
	synth := atNewSynth(t, atEnable)
	synth.NoteOn(0, 60, 100)
	a, _ := atRender(synth, 256)

	ref := atNewSynth(t, nil)
	ref.NoteOn(0, 60, 100)
	b, _ := atRender(ref, 256)

	if d := atMaxDiff(a, b); d != 0 {
		t.Fatalf("enabling aftertouch without pressure changed output: %v", d)
	}
}

func TestAftertouchRuntimeSwitch(t *testing.T) {
	synth := atNewSynth(t, atEnable)
	synth.NoteOn(0, 60, 100)
	synth.PolyphonicKeyPressure(0, 60, 127)
	atRender(synth, 64)

	synth.SetAftertouchEnabled(false)
	if synth.IsAftertouchEnabled() {
		t.Fatal("aftertouch should be off")
	}
	atRender(synth, 64)
	if g := synth.KeyAftertouchGain(0, 60); g != 1 {
		t.Fatalf("disabled gain = %v, want 1", g)
	}

	// Re-enabling must not resurrect the pressure that was cleared.
	synth.SetAftertouchEnabled(true)
	atRender(synth, 64)
	if g := synth.KeyAftertouchGain(0, 60); g != 1 {
		t.Fatalf("re-enabled gain = %v, want 1", g)
	}
}

func TestAftertouchSensitivitySaneValues(t *testing.T) {
	for _, value := range []float32{0, -1, float32(math.NaN()), 1e9} {
		synth := atNewSynth(t, func(s *SynthesizerSettings) {
			s.EnableAftertouch = true
			s.AftertouchSensitivity = value
		})
		if !(synth.AftertouchSensitivity > 0) || synth.AftertouchSensitivity > synth_MaxAftertouchSensitivity {
			t.Fatalf("sensitivity %v was not normalized: %v", value, synth.AftertouchSensitivity)
		}

		synth.NoteOn(0, 60, 100)
		synth.ChannelPressure(0, 127)
		synth.PolyphonicKeyPressure(0, 60, 127)
		atRender(synth, 64)
		g := synth.KeyAftertouchGain(0, 60)
		if !(g >= 1 && g <= aftertouch_MaxGain) {
			t.Fatalf("gain %v out of range for sensitivity %v", g, value)
		}
	}
}

// atMidiFile builds a format 0 MIDI file with the given track events. The
// events are given as delta ticks already encoded with their status bytes.
func atMidiFile(t *testing.T, events [][]byte) *MidiFile {
	t.Helper()

	var track bytes.Buffer
	for _, e := range events {
		track.Write(e)
	}

	var out bytes.Buffer
	out.WriteString("MThd")
	binary.Write(&out, binary.BigEndian, int32(6))
	binary.Write(&out, binary.BigEndian, int16(0)) // format 0
	binary.Write(&out, binary.BigEndian, int16(1)) // one track
	binary.Write(&out, binary.BigEndian, int16(480))
	out.WriteString("MTrk")
	binary.Write(&out, binary.BigEndian, int32(track.Len()))
	out.Write(track.Bytes())

	midiFile, err := NewMidiFile(bytes.NewReader(out.Bytes()))
	if err != nil {
		t.Fatalf("NewMidiFile: %v", err)
	}
	return midiFile
}

// Requirement 1/3 end to end: a MIDI file that sets polyphonic pressure on C,
// then channel pressure, must reach the synthesizer through the sequencer.
func TestAftertouchMidiFileSequencer(t *testing.T) {
	midiFile := atMidiFile(t, [][]byte{
		{0x00, 0x90, 60, 100},          // note on C
		{0x00, 0x90, 64, 100},          // note on E
		{0x00, 0xA0, 60, 127},          // polyphonic pressure on C
		{0x00, 0xD0, 127},              // channel pressure (2 byte message)
		{0x83, 0x60, 0xFF, 0x2F, 0x00}, // end of track
	})

	for _, enabled := range []bool{false, true} {
		sf, err := NewSoundFont(bytes.NewReader(atSF2()))
		if err != nil {
			t.Fatal(err)
		}
		settings := atNewSettings()
		settings.EnableAftertouch = enabled
		synth, err := NewSynthesizer(sf, settings)
		if err != nil {
			t.Fatal(err)
		}

		seq := NewMidiFileSequencer(synth)
		seq.Play(midiFile, false)
		atRender(synth, 64)
		seq.Render(make([]float32, 64), make([]float32, 64))

		c := synth.KeyAftertouchGain(0, 60)
		e := synth.KeyAftertouchGain(0, 64)
		if !enabled {
			if c != 1 || e != 1 {
				t.Fatalf("disabled sequencer gains = %v/%v, want 1/1", c, e)
			}
			continue
		}
		if math.Abs(float64(c)-atGain(127)*atGain(127)) > 1e-4 {
			t.Fatalf("sequencer C gain = %v, want %v", c, atGain(127)*atGain(127))
		}
		if math.Abs(float64(e)-atGain(127)) > 1e-4 {
			t.Fatalf("sequencer E gain = %v, want %v", e, atGain(127))
		}
	}
}
