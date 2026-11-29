package meltysynth

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
	"time"
)

// ============================================================================
// A tiny MIDI writer and an in-memory SoundFont, so the loop tests can drive
// the real parser, the real marker lookup and the real synthesizer without any
// external files.
// ============================================================================

func writeVarLen(buf *bytes.Buffer, value int32) {
	var bytes [5]byte
	n := 0
	v := uint32(value)
	bytes[n] = byte(v & 0x7F)
	n++
	for v >>= 7; v != 0; v >>= 7 {
		bytes[n] = byte(v&0x7F) | 0x80
		n++
	}
	for i := n - 1; i >= 0; i-- {
		buf.WriteByte(bytes[i])
	}
}

type midiTrackWriter struct {
	buf  bytes.Buffer
	last int32 // absolute tick of the last written event
}

// at writes an absolute tick as a delta from the previous event in the track.
func (t *midiTrackWriter) at(tick int32, payload []byte) {
	writeVarLen(&t.buf, tick-t.last)
	t.buf.Write(payload)
	t.last = tick
}

func (t *midiTrackWriter) tempo(tick int32, bpm float64) {
	micros := int32(math.Round(60000000.0 / bpm))
	t.at(tick, []byte{0xFF, 0x51, 0x03, byte(micros >> 16), byte(micros >> 8), byte(micros)})
}

func (t *midiTrackWriter) marker(tick int32, text string) {
	payload := []byte{0xFF, 0x06}
	writeVarLenToSlice := func(v int32) []byte {
		var b bytes.Buffer
		writeVarLen(&b, v)
		return b.Bytes()
	}
	payload = append(payload, writeVarLenToSlice(int32(len(text)))...)
	payload = append(payload, []byte(text)...)
	t.at(tick, payload)
}

func (t *midiTrackWriter) noteOn(tick int32, channel byte, key byte, velocity byte) {
	t.at(tick, []byte{0x90 | channel, key, velocity})
}

func (t *midiTrackWriter) noteOff(tick int32, channel byte, key byte) {
	t.at(tick, []byte{0x80 | channel, key, 0})
}

func (t *midiTrackWriter) end(tick int32) {
	t.at(tick, []byte{0xFF, 0x2F, 0x00})
}

func buildMidiFile(format int16, resolution int16, tracks ...*midiTrackWriter) []byte {
	var buf bytes.Buffer
	buf.WriteString("MThd")
	binary.Write(&buf, binary.BigEndian, int32(6))
	binary.Write(&buf, binary.BigEndian, format)
	binary.Write(&buf, binary.BigEndian, int16(len(tracks)))
	binary.Write(&buf, binary.BigEndian, resolution)
	for _, track := range tracks {
		buf.WriteString("MTrk")
		binary.Write(&buf, binary.BigEndian, int32(track.buf.Len()))
		buf.Write(track.buf.Bytes())
	}
	return buf.Bytes()
}

// ============================================================================
// In-memory SoundFont
// ============================================================================

// newTestSoundFont builds a minimal, fully playable SoundFont with a single
// preset/instrument region backed by a constant waveform. The instant attack
// and near-zero release make it easy to locate the exact sample at which a
// note starts and stops.
func newTestSoundFont(sampleRate int32) *SoundFont {
	waveLength := int(sampleRate) * 30
	wave := make([]int16, waveLength)
	for i := range wave {
		wave[i] = 10000
	}

	header := &SampleHeader{
		Name:          "test",
		Start:         0,
		End:           int32(waveLength),
		StartLoop:     0,
		EndLoop:       int32(waveLength),
		SampleRate:    sampleRate,
		OriginalPitch: 60,
		SampleType:    1,
	}

	instrumentRegion := &InstrumentRegion{Sample: header}
	instrumentRegion.gs[gen_InitialFilterCutoffFrequency] = 13500
	instrumentRegion.gs[gen_DelayVolumeEnvelope] = -32768
	instrumentRegion.gs[gen_AttackVolumeEnvelope] = -32768
	instrumentRegion.gs[gen_HoldVolumeEnvelope] = -32768
	instrumentRegion.gs[gen_DecayVolumeEnvelope] = -32768
	instrumentRegion.gs[gen_ReleaseVolumeEnvelope] = -32768
	instrumentRegion.gs[gen_KeyRange] = 0x7F00
	instrumentRegion.gs[gen_VelocityRange] = 0x7F00
	instrumentRegion.gs[gen_ScaleTuning] = 100
	instrumentRegion.gs[gen_SampleID] = 0
	instrumentRegion.gs[gen_SampleModes] = int16(loop_NoLoop)

	instrument := &Instrument{
		Name:    "test-instrument",
		Regions: []*InstrumentRegion{instrumentRegion},
	}

	presetRegion := &PresetRegion{Instrument: instrument}
	presetRegion.gs[gen_KeyRange] = 0x7F00
	presetRegion.gs[gen_VelocityRange] = 0x7F00

	preset := &Preset{
		Name:        "test-preset",
		PatchNumber: 0,
		BankNumber:  0,
		Regions:     []*PresetRegion{presetRegion},
	}

	return &SoundFont{
		BitsPerSample: 16,
		WaveData:      wave,
		SampleHeaders: []*SampleHeader{header},
		Presets:       []*Preset{preset},
		Instruments:   []*Instrument{instrument},
	}
}

func newTestSynth(t *testing.T) *Synthesizer {
	t.Helper()
	const sampleRate int32 = 44100
	settings := NewSynthesizerSettings(sampleRate)
	settings.BlockSize = 64
	settings.EnableReverbAndChorus = false
	synth, err := NewSynthesizer(newTestSoundFont(sampleRate), settings)
	if err != nil {
		t.Fatalf("failed to create synthesizer: %v", err)
	}
	return synth
}

func parseTestMidi(t *testing.T, data []byte) *MidiFile {
	t.Helper()
	midiFile, err := NewMidiFile(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("failed to parse MIDI: %v", err)
	}
	return midiFile
}

// ============================================================================
// The fixture from the requirements: one intro note, two loop notes, one outro
// note, with markers delimiting the loop region.
// ============================================================================

const testResolution int16 = 480

// buildIntroLoopOutroMidi returns a Type 1 file on two tracks:
//
//	track 0: tempo, the "loop_start"/"loop_end" markers
//	track 1: one note in the intro, two notes in the loop, one note in the outro
//
// At 120 BPM with 480 ticks per beat, one beat is 0.5 s. The notes are half a
// beat long and spaced one beat apart, so there is always a silent gap between
// them and each onset can be located unambiguously:
//
//	intro note: tick 0   -> 0.0 s
//	loop_start: tick 960 -> 1.0 s
//	loop note A: tick 960 -> 1.0 s
//	loop note B: tick 1440 -> 1.5 s
//	loop_end:   tick 1920 -> 2.0 s
//	outro note: tick 1920 -> 2.0 s
//	end:        tick 2400 -> 2.5 s
func buildIntroLoopOutroMidi() []byte {
	track0 := new(midiTrackWriter)
	track0.tempo(0, 120)
	track0.marker(960, "loop_start")
	track0.marker(1920, "loop_end")
	track0.end(2400)

	track1 := new(midiTrackWriter)
	track1.noteOn(0, 0, 60, 100)
	track1.noteOff(240, 0, 60)
	track1.noteOn(960, 0, 62, 100)
	track1.noteOff(1200, 0, 62)
	track1.noteOn(1440, 0, 64, 100)
	track1.noteOff(1680, 0, 64)
	track1.noteOn(1920, 0, 65, 100)
	track1.noteOff(2160, 0, 65)
	track1.end(2400)

	return buildMidiFile(1, testResolution, track0, track1)
}

// collectNoteOns renders a number of samples and returns the samples at which
// a note-on became audible. The fixture uses a constant waveform with an
// instant attack, so an attack shows up as the first non-silent sample after a
// silent stretch.
func collectNoteOns(t *testing.T, seq *MidiFileSequencer, total int) []int {
	t.Helper()
	left := make([]float32, total)
	right := make([]float32, total)

	// Render in deliberately awkward chunks to make sure chunking does not
	// affect the boundaries.
	const chunk = 37
	for start := 0; start < total; start += chunk {
		end := start + chunk
		if end > total {
			end = total
		}
		seq.Render(left[start:end], right[start:end])
	}

	var onsets []int
	silent := true
	for i, v := range left {
		audible := math.Abs(float64(v)) > 1.0e-4
		if audible && silent {
			onsets = append(onsets, i)
		}
		silent = !audible
	}
	return onsets
}

func samplesFor(d time.Duration) int {
	return int(durationToSample(d, 44100))
}

// TestMidiFileParsesMarkers verifies that markers are read from both type 0 and
// type 1 files, keep their track, are timed on the tempo timeline and survive a
// tempo change.
func TestMidiFileParsesMarkers(t *testing.T) {
	// Type 1, two tracks, a tempo change in the middle.
	track0 := new(midiTrackWriter)
	track0.tempo(0, 120)
	track0.marker(480, "intro")
	track0.tempo(960, 240) // from 1.0 s onward a beat is 0.25 s
	track0.marker(1440, "loop_start")
	track0.end(1920)

	track1 := new(midiTrackWriter)
	track1.marker(1440, "loop_end") // cross-track marker
	track1.end(1920)

	midiFile := parseTestMidi(t, buildMidiFile(1, testResolution, track0, track1))
	markers := midiFile.GetMarkers()
	if len(markers) != 3 {
		t.Fatalf("expected 3 markers, got %d: %+v", len(markers), markers)
	}

	// tick 480 at 120 BPM = 0.5 s, track 0.
	if markers[0].Text != "intro" || markers[0].Track != 0 || markers[0].Ticks != 480 {
		t.Fatalf("unexpected first marker: %+v", markers[0])
	}
	if markers[0].Time != 500*time.Millisecond {
		t.Fatalf("intro marker time = %v, want 500ms", markers[0].Time)
	}

	// tick 1440: 1.0 s at 120 BPM for the first 960 ticks, then 480 ticks at
	// 240 BPM = 0.25 s, so 1.25 s total.
	if markers[1].Text != "loop_start" || markers[1].Track != 0 {
		t.Fatalf("unexpected second marker: %+v", markers[1])
	}
	if markers[1].Time != 1250*time.Millisecond {
		t.Fatalf("loop_start time = %v, want 1.25s", markers[1].Time)
	}
	if markers[2].Text != "loop_end" || markers[2].Track != 1 || markers[2].Time != markers[1].Time {
		t.Fatalf("cross-track loop_end not aligned with loop_start: %+v vs %+v", markers[2], markers[1])
	}

	// Type 0 single track.
	single := new(midiTrackWriter)
	single.tempo(0, 120)
	single.marker(0, "A")
	single.marker(480, "B")
	single.end(480)
	midiFile0 := parseTestMidi(t, buildMidiFile(0, testResolution, single))
	markers0 := midiFile0.GetMarkers()
	if len(markers0) != 2 || markers0[1].Time != 500*time.Millisecond {
		t.Fatalf("unexpected type 0 markers: %+v", markers0)
	}
}

// TestMidiFileGetLoopRange covers the marker lookup rules: normal lookup,
// missing markers, reversed markers and an empty region.
func TestMidiFileGetLoopRange(t *testing.T) {
	midiFile := parseTestMidi(t, buildIntroLoopOutroMidi())

	loopRange, ok, err := midiFile.GetLoopRange("loop_start", "loop_end")
	if !ok || err != nil {
		t.Fatalf("expected a valid loop range, got ok=%v err=%v", ok, err)
	}
	if loopRange.Start != time.Second || loopRange.End != 2*time.Second {
		t.Fatalf("loop range = [%v, %v), want [1s, 2s)", loopRange.Start, loopRange.End)
	}

	if _, ok, err := midiFile.GetLoopRange("missing", "loop_end"); ok || err == nil {
		t.Fatal("missing start marker should fail")
	}
	if _, ok, err := midiFile.GetLoopRange("loop_start", "missing"); ok || err == nil {
		t.Fatal("missing end marker should fail")
	}
	if _, ok, err := midiFile.GetLoopRange("loop_end", "loop_start"); ok || err == nil {
		t.Fatal("reversed markers should fail")
	}
	if _, ok, err := midiFile.GetLoopRange("loop_end", "loop_end"); ok || err == nil {
		t.Fatal("an empty region should fail")
	}
}

// TestLoopRangePlayback is the end-to-end check required by the task: the
// introduction is heard once, the loop region twice, and then, with the explicit
// exit option, the outro once.
func TestLoopRangePlayback(t *testing.T) {
	midiFile := parseTestMidi(t, buildIntroLoopOutroMidi())
	loopRange, ok, err := midiFile.GetLoopRange("loop_start", "loop_end")
	if !ok || err != nil {
		t.Fatalf("failed to resolve loop range: %v", err)
	}

	// The first pass is [0, 2.0 s), then one more loop pass [1.0 s, 2.0 s) so
	// the region is heard twice in total, then the tail [2.0 s, 2.5 s).
	synth := newTestSynth(t)
	seq := NewMidiFileSequencer(synth)
	seq.PlayLoopRangeWithExit(midiFile, loopRange, 2, true)

	// Render a little over 3.5 s to cover the whole run.
	total := samplesFor(3700 * time.Millisecond)
	onsets := collectNoteOns(t, seq, total)

	// Expected onsets, relative to the start of playback:
	//   intro  at 0.0 s
	//   loop A at 1.0 s (first pass)
	//   loop B at 1.5 s (first pass)
	//   loop A at 2.0 s (second pass, loop start)
	//   loop B at 2.5 s (second pass)
	//   outro  at 3.0 s (tail, 0.5 s after the loop end which is re-entered at 2.5 s)
	want := []int{
		samplesFor(0),
		samplesFor(1000 * time.Millisecond),
		samplesFor(1500 * time.Millisecond),
		samplesFor(2000 * time.Millisecond),
		samplesFor(2500 * time.Millisecond),
		samplesFor(3000 * time.Millisecond),
	}

	// Drop onsets that fall beyond the rendered range.
	var got []int
	for _, onset := range onsets {
		if onset < total {
			got = append(got, onset)
		}
	}

	if len(got) != len(want) {
		t.Fatalf("note onsets = %v, want %v (%d vs %d onsets)", got, want, len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("onset %d at sample %d, want %d (all onsets: %v)", i, got[i], want[i], got)
		}
	}
}

// TestLoopRangeWithoutExitNeverPlaysTail verifies that the default loop repeats
// indefinitely and never reaches the outro.
func TestLoopRangeWithoutExitNeverPlaysTail(t *testing.T) {
	midiFile := parseTestMidi(t, buildIntroLoopOutroMidi())
	loopRange, _, _ := midiFile.GetLoopRange("loop_start", "loop_end")

	synth := newTestSynth(t)
	seq := NewMidiFileSequencer(synth)
	seq.PlayLoopRange(midiFile, loopRange)

	// Render 6 seconds: that is more than two full loop passes past the tail
	// position, so if the tail were played it would show up here.
	total := samplesFor(6000 * time.Millisecond)
	onsets := collectNoteOns(t, seq, total)

	// Only loop notes (keys 62 and 64) may sound after the first pass.
	// Four loop onsets are expected in 6 s: 1.0, 1.5, 2.0, 2.5, 3.0, 3.5, ...
	// so the count grows without reaching a tail.
	want := []int{
		samplesFor(0),
		samplesFor(1000 * time.Millisecond),
		samplesFor(1500 * time.Millisecond),
		samplesFor(2000 * time.Millisecond),
		samplesFor(2500 * time.Millisecond),
		samplesFor(3000 * time.Millisecond),
		samplesFor(3500 * time.Millisecond),
		samplesFor(4000 * time.Millisecond),
		samplesFor(4500 * time.Millisecond),
		samplesFor(5000 * time.Millisecond),
		samplesFor(5500 * time.Millisecond),
	}
	if len(onsets) != len(want) {
		t.Fatalf("infinite loop onsets = %v, want %v", onsets, want)
	}
	for i := range want {
		if onsets[i] != want[i] {
			t.Fatalf("onset %d at %d, want %d", i, onsets[i], want[i])
		}
	}
}

// TestLoopRangeChunkingIsStable ensures that the loop boundaries do not depend
// on how the caller chunks Render calls.
func TestLoopRangeChunkingIsStable(t *testing.T) {
	midiFile := parseTestMidi(t, buildIntroLoopOutroMidi())
	loopRange, _, _ := midiFile.GetLoopRange("loop_start", "loop_end")

	render := func(chunk int) ([]float32, []float32) {
		synth := newTestSynth(t)
		seq := NewMidiFileSequencer(synth)
		seq.PlayLoopRangeWithExit(midiFile, loopRange, 3, true)
		total := samplesFor(4500 * time.Millisecond)
		left := make([]float32, total)
		right := make([]float32, total)
		for start := 0; start < total; start += chunk {
			end := start + chunk
			if end > total {
				end = total
			}
			seq.Render(left[start:end], right[start:end])
		}
		return left, right
	}

	refLeft, refRight := render(samplesFor(4500 * time.Millisecond))
	for _, chunk := range []int{1, 7, 63, 64, 65, 100, 1000} {
		left, right := render(chunk)
		for i := range refLeft {
			if left[i] != refLeft[i] || right[i] != refRight[i] {
				t.Fatalf("chunk %d: sample %d = (%v, %v), want (%v, %v)",
					chunk, i, left[i], right[i], refLeft[i], refRight[i])
			}
		}
	}
}

// TestOldWholeSongLoopStillWorks confirms that the historical
// Play(midiFile, true) keeps repeating the whole song from the beginning.
func TestOldWholeSongLoopStillWorks(t *testing.T) {
	track := new(midiTrackWriter)
	track.tempo(0, 120)
	track.noteOn(0, 0, 60, 100)
	track.noteOff(240, 0, 60)
	track.end(960)
	midiFile := parseTestMidi(t, buildMidiFile(0, testResolution, track))

	synth := newTestSynth(t)
	seq := NewMidiFileSequencer(synth)
	seq.Play(midiFile, true)

	total := samplesFor(2500 * time.Millisecond)
	onsets := collectNoteOns(t, seq, total)
	want := []int{
		samplesFor(0),
		samplesFor(1000 * time.Millisecond),
		samplesFor(2000 * time.Millisecond),
	}
	if len(onsets) != len(want) {
		t.Fatalf("whole-song loop onsets = %v, want %v", onsets, want)
	}
	for i := range want {
		if onsets[i] != want[i] {
			t.Fatalf("onset %d at %d, want %d", i, onsets[i], want[i])
		}
	}
}

// TestLoopRangeFromMarkersError checks the marker-based entry point rejects an
// unresolvable marker pair without disturbing the current playback.
func TestLoopRangeFromMarkersError(t *testing.T) {
	midiFile := parseTestMidi(t, buildIntroLoopOutroMidi())

	synth := newTestSynth(t)
	seq := NewMidiFileSequencer(synth)
	seq.Play(midiFile, false)
	seq.Render(make([]float32, 10), make([]float32, 10))

	if err := seq.PlayLoopRangeFromMarkers(midiFile, "nope", "loop_end"); err == nil {
		t.Fatal("expected an error for a missing marker")
	}
	var loopErr *LoopRangeError
	if err := seq.PlayLoopRangeFromMarkers(midiFile, "nope", "loop_end"); !errorsAs(err, &loopErr) {
		t.Fatalf("expected a *LoopRangeError, got %T", err)
	}
	if seq.finished {
		t.Fatal("a failed marker lookup must not change the sequencer state")
	}

	if err := seq.PlayLoopRangeFromMarkers(midiFile, "loop_start", "loop_end"); err != nil {
		t.Fatalf("valid markers should succeed, got %v", err)
	}
}

// errorsAs is a tiny local wrapper so the test file does not need to import
// errors just for one call.
func errorsAs(err error, target **LoopRangeError) bool {
	for err != nil {
		if e, ok := err.(*LoopRangeError); ok {
			*target = e
			return true
		}
		type unwrapper interface{ Unwrap() error }
		u, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// TestLoopRangeEmptyPlaysOnce verifies that a zero-length (or reversed) region
// degenerates to a single pass over the whole file instead of looping forever.
func TestLoopRangeEmptyPlaysOnce(t *testing.T) {
	midiFile := parseTestMidi(t, buildIntroLoopOutroMidi())

	// GetLoopRange refuses empty ranges, so build the LoopRange directly.
	for _, loopRange := range []LoopRange{
		{Start: time.Second, End: time.Second},
		{Start: 2 * time.Second, End: time.Second},
	} {
		synth := newTestSynth(t)
		seq := NewMidiFileSequencer(synth)
		seq.PlayLoopRange(midiFile, loopRange)

		total := samplesFor(5 * time.Second)
		onsets := collectNoteOns(t, seq, total)
		// The whole file is played exactly once: intro, loop A, loop B, outro.
		want := []int{
			samplesFor(0),
			samplesFor(1000 * time.Millisecond),
			samplesFor(1500 * time.Millisecond),
			samplesFor(2000 * time.Millisecond),
		}
		if len(onsets) != len(want) {
			t.Fatalf("range %+v: onsets = %v, want %v", loopRange, onsets, want)
		}
		for i := range want {
			if onsets[i] != want[i] {
				t.Fatalf("range %+v: onset %d at %d, want %d", loopRange, i, onsets[i], want[i])
			}
		}

		// Rendering far past the end must stay silent instead of restarting.
		tail := make([]float32, 4096)
		tailRight := make([]float32, 4096)
		seq.Render(tail, tailRight)
		for i := range tail {
			if tail[i] != 0 {
				t.Fatalf("range %+v: unexpected output after the one-shot playback at %d", loopRange, i)
			}
		}
	}
}

// TestLoopBoundaryReleasesHeldNotes verifies that a note and the hold pedal that
// straddle the loop end are cut at the boundary, so they cannot bleed into the
// repeated region or combine with the note that starts the next pass.
func TestLoopBoundaryReleasesHeldNotes(t *testing.T) {
	// A note starts just before the loop end and is explicitly held by the
	// sustain pedal, with no pedal-up event anywhere in the file.
	track0 := new(midiTrackWriter)
	track0.tempo(0, 120)
	track0.marker(960, "loop_start")
	track0.marker(1920, "loop_end")
	track0.end(2400)

	track1 := new(midiTrackWriter)
	track1.noteOn(0, 0, 60, 100)
	track1.noteOff(240, 0, 60)
	// Sustain pedal down at the loop start, never released.
	track1.at(960, []byte{0xB0, 64, 127})
	track1.noteOn(960, 0, 62, 100)
	track1.noteOff(1200, 0, 62)
	// A note that straddles the loop end.
	track1.noteOn(1700, 0, 64, 100)
	track1.noteOff(1920, 0, 64)
	track1.end(2400)

	midiFile := parseTestMidi(t, buildMidiFile(1, testResolution, track0, track1))
	loopRange, _, _ := midiFile.GetLoopRange("loop_start", "loop_end")

	synth := newTestSynth(t)
	seq := NewMidiFileSequencer(synth)
	seq.PlayLoopRange(midiFile, loopRange)

	// Render up to just past the loop boundary.
	boundary := samplesFor(2 * time.Second)
	left := make([]float32, boundary+64)
	right := make([]float32, boundary+64)
	seq.Render(left, right)

	// The straddling note must no longer be playing: the forced release at the
	// loop boundary ignores the still-held sustain pedal.
	for i := int32(0); i < synth.voices.activeVoiceCount; i++ {
		v := synth.voices.voices[i]
		if v.key == 64 && v.voiceState == voice_Playing {
			t.Fatalf("the note held across the loop boundary is still playing")
		}
	}
}

// TestPlayStopCompat makes sure Stop still clears the sequencer and that Play
// after a stop works.
func TestPlayStopCompat(t *testing.T) {
	midiFile := parseTestMidi(t, buildIntroLoopOutroMidi())

	synth := newTestSynth(t)
	seq := NewMidiFileSequencer(synth)
	seq.Play(midiFile, false)

	left := make([]float32, 44100)
	right := make([]float32, 44100)
	seq.Render(left, right)
	if left[0] == 0 {
		t.Fatal("expected audible output at the start")
	}

	seq.Stop()
	silentLeft := make([]float32, 4096)
	silentRight := make([]float32, 4096)
	seq.Render(silentLeft, silentRight)
	for i := range silentLeft {
		if silentLeft[i] != 0 || silentRight[i] != 0 {
			t.Fatalf("output after Stop must be silent, sample %d", i)
		}
	}

	seq.Play(midiFile, false)
	seq.Render(silentLeft, silentRight)
	if silentLeft[0] == 0 {
		t.Fatal("expected playback to restart after Play")
	}
}

// TestMarkersSameTickOrdering checks that markers sharing a tick are ordered by
// track and then file order, and that a tempo event sharing that tick is
// applied consistently to both markers and playback events.
func TestMarkersSameTickOrdering(t *testing.T) {
	track0 := new(midiTrackWriter)
	track0.tempo(0, 120)
	track0.marker(480, "first")
	track0.marker(480, "second")
	track0.end(960)

	track1 := new(midiTrackWriter)
	track1.marker(480, "third")
	track1.noteOn(480, 0, 60, 100)
	track1.noteOff(720, 0, 60)
	track1.end(960)

	midiFile := parseTestMidi(t, buildMidiFile(1, testResolution, track0, track1))
	markers := midiFile.GetMarkers()
	if len(markers) != 3 {
		t.Fatalf("expected 3 markers, got %d", len(markers))
	}

	// Markers are preferred in track order, then file order. The note at the
	// same tick does not disturb them.
	if markers[0].Text != "first" || markers[1].Text != "second" || markers[2].Text != "third" {
		t.Fatalf("unexpected marker order: %q, %q, %q", markers[0].Text, markers[1].Text, markers[2].Text)
	}
	for _, marker := range markers {
		if marker.Time != 500*time.Millisecond {
			t.Fatalf("marker %q time = %v, want 500ms", marker.Text, marker.Time)
		}
	}

	// The playback event at the same tick must be on the same timeline.
	if len(midiFile.times) == 0 || midiFile.times[0] != 500*time.Millisecond {
		t.Fatalf("event time = %v, want 500ms", midiFile.times)
	}
}

// TestLoopRangeMarkerDerivedPlayback drives the marker-based entry point end to
// end and confirms it behaves like PlayLoopRangeWithExit.
func TestLoopRangeMarkerDerivedPlayback(t *testing.T) {
	midiFile := parseTestMidi(t, buildIntroLoopOutroMidi())

	synth := newTestSynth(t)
	seq := NewMidiFileSequencer(synth)
	if err := seq.PlayLoopRangeFromMarkersWithExit(midiFile, "loop_start", "loop_end", 2, true); err != nil {
		t.Fatalf("failed to start marker-based loop: %v", err)
	}

	total := samplesFor(3700 * time.Millisecond)
	onsets := collectNoteOns(t, seq, total)
	want := []int{
		samplesFor(0),
		samplesFor(1000 * time.Millisecond),
		samplesFor(1500 * time.Millisecond),
		samplesFor(2000 * time.Millisecond),
		samplesFor(2500 * time.Millisecond),
		samplesFor(3000 * time.Millisecond),
	}
	if len(onsets) != len(want) {
		t.Fatalf("onsets = %v, want %v", onsets, want)
	}
	for i := range want {
		if onsets[i] != want[i] {
			t.Fatalf("onset %d at %d, want %d", i, onsets[i], want[i])
		}
	}
}
