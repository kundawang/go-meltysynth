package meltysynth

import (
	"bytes"
	"testing"
	"time"
)

// midiFileBuilder assembles a Standard MIDI File in memory for tests.
type midiFileBuilder struct {
	format     int16
	resolution int16
	tracks     [][]byte
}

func newMidiFileBuilder(format int16, resolution int16) *midiFileBuilder {
	return &midiFileBuilder{format: format, resolution: resolution}
}

// addTrack appends a track. Each event's delta is relative to the previous
// event in the same track; the end-of-track event is added automatically.
func (b *midiFileBuilder) addTrack(events ...midiTestEvent) *midiFileBuilder {
	track := make([]byte, 0, 64)
	for _, event := range events {
		track = append(track, encodeVariableLength(event.delta)...)
		track = append(track, event.data...)
	}
	// End of track.
	track = append(track, 0x00, 0xFF, 0x2F, 0x00)
	b.tracks = append(b.tracks, track)
	return b
}

type midiTestEvent struct {
	delta int32
	data  []byte
}

func midiNoteOff(delta int32, channel byte, key byte) midiTestEvent {
	return midiTestEvent{delta, []byte{byte(0x80 | channel), key, 0x40}}
}

func midiNoteOn(delta int32, channel byte, key byte) midiTestEvent {
	return midiTestEvent{delta, []byte{byte(0x90 | channel), key, 0x64}}
}

func midiTempo(delta int32, microseconds int) midiTestEvent {
	return midiTestEvent{delta, []byte{0xFF, 0x51, 0x03, byte(microseconds >> 16), byte(microseconds >> 8), byte(microseconds)}}
}

func midiMeta(delta int32, metaType byte, data []byte) midiTestEvent {
	payload := append([]byte{0xFF, metaType}, encodeVariableLength(int32(len(data)))...)
	payload = append(payload, data...)
	return midiTestEvent{delta, payload}
}

func midiLyric(delta int32, text string) midiTestEvent {
	return midiMeta(delta, metaEventLyric, []byte(text))
}

func midiText(delta int32, text string) midiTestEvent {
	return midiMeta(delta, metaEventText, []byte(text))
}

func encodeVariableLength(value int32) []byte {
	if value == 0 {
		return []byte{0}
	}
	var buffer [4]byte
	var count int
	for v := value & 0x7F; ; v = value & 0x7F {
		buffer[count] = byte(v)
		count++
		value >>= 7
		if value == 0 {
			break
		}
	}
	result := make([]byte, count)
	for i := 0; i < count; i++ {
		result[i] = buffer[count-1-i]
		if i < count-1 {
			result[i] |= 0x80
		}
	}
	return result
}

func (b *midiFileBuilder) bytes() []byte {
	var buf bytes.Buffer
	// MThd
	buf.WriteString("MThd")
	writeInt32(&buf, 6)
	writeInt16(&buf, b.format)
	writeInt16(&buf, int16(len(b.tracks)))
	writeInt16(&buf, b.resolution)
	for _, track := range b.tracks {
		buf.WriteString("MTrk")
		writeInt32(&buf, int32(len(track)))
		buf.Write(track)
	}
	return buf.Bytes()
}

func writeInt16(buf *bytes.Buffer, value int16) {
	buf.Write([]byte{byte(value >> 8), byte(value)})
}

func writeInt32(buf *bytes.Buffer, value int32) {
	buf.Write([]byte{byte(value >> 24), byte(value >> 16), byte(value >> 8), byte(value)})
}

func mustParseMidi(t *testing.T, data []byte) *MidiFile {
	t.Helper()
	mf, err := NewMidiFile(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("NewMidiFile failed: %v", err)
	}
	return mf
}

// referenceMIDIBytes is the fixed fixture used to check ordering and seconds:
// resolution 96, format 1, two tracks.
//
// Track 0 holds a note pair and the tempo changes: 120 BPM at tick 0 and
// 80 BPM at tick 240. Track 1 (karaoke) holds a lyric at tick 0, then an
// ordinary text and a lyric, both at tick 480.
//
// Expected times: tick 0 = 0s; tick 240 = 1.25s; tick 480 = 3.125s.
func referenceMIDIBytes() []byte {
	b := newMidiFileBuilder(1, 96)
	b.addTrack(
		midiTempo(0, 500000),
		midiTempo(240, 750000),
		midiNoteOn(0, 0, 60),
		midiNoteOff(10, 0, 60),
	)
	b.addTrack(
		midiLyric(0, "tick0"),
		midiText(480, "text480"),
		midiLyric(0, "lyric480"),
	)
	return b.bytes()
}

func TestMidiFileTextEventsReference(t *testing.T) {
	mf := mustParseMidi(t, referenceMIDIBytes())

	events := mf.GetTextEvents()
	if len(events) != 3 {
		t.Fatalf("expected 3 text events, got %d: %+v", len(events), events)
	}

	// Ordered by tick, then track: the tick0 lyric precedes both tick480 events.
	want := []struct {
		tick  int32
		track int
		kind  MidiTextKind
		text  string
		at    time.Duration
	}{
		{0, 1, MidiTextKindLyric, "tick0", 0},
		{480, 1, MidiTextKindText, "text480", 3125 * time.Millisecond},
		{480, 1, MidiTextKindLyric, "lyric480", 3125 * time.Millisecond},
	}
	for i, w := range want {
		e := events[i]
		if e.Tick != w.tick || e.Track != w.track || e.Kind != w.kind || e.Text != w.text || e.Time != w.at {
			t.Errorf("event %d = %+v, want tick=%d track=%d kind=%v text=%q time=%v",
				i, e, w.tick, w.track, w.kind, w.text, w.at)
		}
		if !e.UTF8Valid {
			t.Errorf("event %d should be reported as valid UTF-8", i)
		}
	}

	// Tempo at tick 240 shortens the tick to 1.25s, so tick 480 is 3.125s.
	if events[1].Time != events[2].Time {
		t.Errorf("same-tick events must share a time, got %v and %v", events[1].Time, events[2].Time)
	}

	lyrics := mf.GetLyricEvents()
	if len(lyrics) != 2 || lyrics[0].Text != "tick0" || lyrics[1].Text != "lyric480" {
		t.Fatalf("unexpected lyric filter result: %+v", lyrics)
	}
	if len(mf.GetTextEvents()) == len(lyrics) {
		t.Error("text and lyric events must be distinguished")
	}
}

func TestMidiFileTextEventTempoChangeOnOtherTrack(t *testing.T) {
	// Tempo change sits on track 0 while the lyrics are on track 1; the event
	// time must still reflect the cross-track tempo change.
	events := mustParseMidi(t, referenceMIDIBytes()).GetTextEvents()
	if len(events) != 3 {
		t.Fatalf("expected 3 events, got %d", len(events))
	}
	// Tick 0 -> 0s. Tick 240 at 120 BPM -> 1.25s, then 240 ticks at 80 BPM
	// -> 1.875s, so tick 480 -> 3.125s.
	if events[1].Time != 3125*time.Millisecond || events[2].Time != 3125*time.Millisecond {
		t.Errorf("cross-track tempo timing wrong: %v, %v", events[1].Time, events[2].Time)
	}
}

func TestMidiFileTextEventSameTickOnDifferentTracks(t *testing.T) {
	// Both tracks use absolute ticks; events at the same tick are ordered by
	// track index, and events within a track keep their file order.
	b := newMidiFileBuilder(1, 96)
	b.addTrack(
		midiTempo(0, 500000),
		midiLyric(480, "track0-a"),
		midiMeta(0, metaEventLyric, []byte("track0-b")),
	)
	b.addTrack(
		midiLyric(480, "track1-a"),
	)

	events := mustParseMidi(t, b.bytes()).GetTextEvents()
	if len(events) != 3 {
		t.Fatalf("expected 3 events, got %d", len(events))
	}
	// 480 ticks at resolution 96 and 120 BPM is 5 beats, i.e. 2.5 seconds.
	want := []string{"track0-a", "track0-b", "track1-a"}
	for i, text := range want {
		if events[i].Text != text || events[i].Time != 2500*time.Millisecond {
			t.Errorf("event %d = %+v, want text %q at 2.5s", i, events[i], text)
		}
	}
}

func TestMidiFileTextEventEmptyPayload(t *testing.T) {
	b := newMidiFileBuilder(1, 96)
	b.addTrack(
		midiTempo(0, 500000),
		midiLyric(96, ""),
		midiText(0, ""),
	)

	events := mustParseMidi(t, b.bytes()).GetTextEvents()
	if len(events) != 2 {
		t.Fatalf("empty text must be reported, got %d events", len(events))
	}
	for i, e := range events {
		if e.Text != "" || len(e.Raw) != 0 || !e.UTF8Valid {
			t.Errorf("event %d = %+v, want empty but valid UTF-8", i, e)
		}
		// 96 ticks at resolution 96 and 120 BPM is one beat, i.e. 0.5 seconds.
		if e.Time != 500*time.Millisecond {
			t.Errorf("event %d time = %v, want 0.5s", i, e.Time)
		}
	}
}

func TestMidiFileTextEventInvalidUTF8(t *testing.T) {
	raw := []byte{0xFF, 0xFE, 'a'}
	b := newMidiFileBuilder(1, 96)
	b.addTrack(
		midiTempo(0, 500000),
		midiMeta(0, metaEventLyric, raw),
	)

	events := mustParseMidi(t, b.bytes()).GetTextEvents()
	if len(events) != 1 {
		t.Fatalf("invalid UTF-8 event must be preserved, got %d events", len(events))
	}
	e := events[0]
	if e.UTF8Valid {
		t.Error("payload should be reported as invalid UTF-8")
	}
	if e.Text != "" {
		t.Errorf("Text must be empty for invalid UTF-8, got %q", e.Text)
	}
	if !bytes.Equal(e.Raw, raw) {
		t.Errorf("Raw = %v, want original bytes %v", e.Raw, raw)
	}
}

func TestMidiFileTextEventUTF8(t *testing.T) {
	text := "歌"
	b := newMidiFileBuilder(1, 96)
	b.addTrack(midiTempo(0, 500000), midiLyric(0, text))

	events := mustParseMidi(t, b.bytes()).GetTextEvents()
	if len(events) != 1 || !events[0].UTF8Valid || events[0].Text != text {
		t.Fatalf("unexpected UTF-8 result: %+v", events)
	}
	if !bytes.Equal(events[0].Raw, []byte(text)) {
		t.Errorf("Raw = %v, want %v", events[0].Raw, []byte(text))
	}
}

func TestMidiFileTextEventTruncated(t *testing.T) {
	// Lyric declares 3 bytes but only 1 follows; this must be a hard error.
	b := newMidiFileBuilder(1, 96)
	track := []byte{}
	track = append(track, 0x00, 0xFF, 0x51, 0x03, 0x07, 0xA1, 0x20)
	track = append(track, 0x00, 0xFF, byte(metaEventLyric), 0x03, 'x')
	b.tracks = append(b.tracks, track)

	if _, err := NewMidiFile(bytes.NewReader(b.bytes())); err == nil {
		t.Fatal("expected an error for truncated lyric payload")
	}
}

func TestMidiFileTextEventsFormat0(t *testing.T) {
	// Format 0 has a single track; tempo changes and lyrics share it.
	b := newMidiFileBuilder(0, 96)
	b.addTrack(
		midiTempo(0, 500000), // 120 BPM
		midiLyric(0, "a"),
		midiLyric(96, "b"),   // 0.5s at 120 BPM
		midiTempo(0, 250000), // 240 BPM from tick 96
		midiLyric(96, "c"),   // +0.25s at 240 BPM
	)

	events := mustParseMidi(t, b.bytes()).GetTextEvents()
	if len(events) != 3 {
		t.Fatalf("expected 3 events, got %d", len(events))
	}
	expected := []struct {
		text string
		at   time.Duration
	}{
		{"a", 0},
		{"b", 500 * time.Millisecond},
		{"c", 750 * time.Millisecond},
	}
	for i, w := range expected {
		if events[i].Text != w.text || events[i].Time != w.at || events[i].Track != 0 {
			t.Errorf("event %d = %+v, want %q at %v on track 0", i, events[i], w.text, w.at)
		}
	}
}

func TestMidiFileTextEventAccessorIsCopy(t *testing.T) {
	mf := mustParseMidi(t, referenceMIDIBytes())
	events := mf.GetTextEvents()
	events[0].Text = "mutated"
	events[0].Raw = append(events[0].Raw, '!')

	again := mf.GetTextEvents()
	if again[0].Text != "tick0" {
		t.Errorf("accessor leaked internal state: %q", again[0].Text)
	}
}

func TestMidiFilePlaybackUnchanged(t *testing.T) {
	// The event merge (messages and times) must not change because text
	// events are now captured. Parse the reference fixture, then the same
	// fixture with the lyric/text events replaced by other meta events (a
	// bookmark) at identical ticks. Since neither kind of meta event feeds
	// playback, the merged messages and times must be identical.
	withText := referenceMIDIBytes()

	withoutText := newMidiFileBuilder(1, 96)
	withoutText.addTrack(
		midiTempo(0, 500000),
		midiTempo(240, 750000),
		midiNoteOn(0, 0, 60),
		midiNoteOff(10, 0, 60),
	)
	withoutText.addTrack(
		midiMeta(0, 0x06, []byte("tick0")),
		midiMeta(480, 0x06, []byte("text480")),
		midiMeta(0, 0x06, []byte("lyric480")),
	)

	a := mustParseMidi(t, withText)
	b := mustParseMidi(t, withoutText.bytes())

	if len(a.messages) != len(b.messages) {
		t.Fatalf("message counts differ: %d vs %d", len(a.messages), len(b.messages))
	}
	for i := range a.messages {
		if a.messages[i] != b.messages[i] || a.times[i] != b.times[i] {
			t.Fatalf("playback event %d changed: %+v/%v vs %+v/%v",
				i, a.messages[i], a.times[i], b.messages[i], b.times[i])
		}
	}
	if a.GetLength() != b.GetLength() {
		t.Fatalf("length changed: %v vs %v", a.GetLength(), b.GetLength())
	}
}
