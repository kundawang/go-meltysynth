package meltysynth

import (
	"bytes"
	"testing"
)

// varLen encodes a MIDI variable-length quantity.
func varLen(value int) []byte {
	var buf []byte
	buf = append(buf, byte(value&0x7F))
	for value >>= 7; value != 0; value >>= 7 {
		buf = append(buf, byte(value&0x7F))
	}
	for i, j := 0, len(buf)-1; i < j; i, j = i+1, j-1 {
		buf[i], buf[j] = buf[j], buf[i]
	}
	for i := 1; i < len(buf); i++ {
		buf[i-1] |= 0x80
	}
	return buf
}

// midiTrack is a sequence of (delta tick, raw event bytes) pairs.
type midiTrack struct {
	events [][]byte
}

func trackEvent(delta int, data ...byte) []byte {
	var ev []byte
	ev = append(ev, varLen(delta)...)
	ev = append(ev, data...)
	return ev
}

func sysexEvent(delta int, data ...byte) []byte {
	var ev []byte
	ev = append(ev, varLen(delta)...)
	ev = append(ev, 0xF0)
	ev = append(ev, varLen(len(data))...)
	ev = append(ev, data...)
	return ev
}

func escapeEvent(delta int, data ...byte) []byte {
	var ev []byte
	ev = append(ev, varLen(delta)...)
	ev = append(ev, 0xF7)
	ev = append(ev, varLen(len(data))...)
	ev = append(ev, data...)
	return ev
}

func endOfTrackEvent(delta int) []byte {
	return trackEvent(delta, 0xFF, 0x2F, 0x00)
}

// buildMidi wraps a single track into a complete format-0 MIDI file.
func buildMidi(t *testing.T, track *midiTrack) *MidiFile {
	t.Helper()

	var trackData []byte
	for _, ev := range track.events {
		trackData = append(trackData, ev...)
	}

	var buf bytes.Buffer
	buf.WriteString("MThd")
	buf.Write([]byte{0, 0, 0, 6}) // header size
	buf.Write([]byte{0, 0})       // format 0
	buf.Write([]byte{0, 1})       // one track
	buf.Write([]byte{0, 0x60})    // 96 ticks per quarter

	buf.WriteString("MTrk")
	length := int32(len(trackData))
	buf.Write([]byte{byte(length >> 24), byte(length >> 16), byte(length >> 8), byte(length)})
	buf.Write(trackData)

	mf, err := NewMidiFile(&buf)
	if err != nil {
		t.Fatalf("failed to parse midi file: %v", err)
	}
	return mf
}

func countTypes(mf *MidiFile) (normal int, gmReset int) {
	for _, msg := range mf.messages {
		switch msg.getMessageType() {
		case msg_GmReset:
			gmReset++
		case msg_Normal:
			normal++
		}
	}
	return normal, gmReset
}

func TestMidiFile_GmSystemOn_Complete(t *testing.T) {
	track := &midiTrack{
		events: [][]byte{
			sysexEvent(0, gmSystemOn[:]...),
			endOfTrackEvent(0),
		},
	}
	mf := buildMidi(t, track)

	normal, gmReset := countTypes(mf)
	if gmReset != 1 {
		t.Fatalf("expected 1 GM reset, got %d", gmReset)
	}
	if normal != 0 {
		t.Fatalf("expected 0 normal messages, got %d", normal)
	}
}

func TestMidiFile_GmSystemOn_SplitAcrossEvents(t *testing.T) {
	track := &midiTrack{
		events: [][]byte{
			// 0xF0 with the first three bytes and no closing 0xF7.
			sysexEvent(0, gmSystemOn[0:3]...),
			// 0xF7 continuation with the remaining bytes, ending in 0xF7.
			escapeEvent(10, gmSystemOn[3:]...),
			endOfTrackEvent(0),
		},
	}
	mf := buildMidi(t, track)

	if _, gmReset := countTypes(mf); gmReset != 1 {
		t.Fatalf("split GM System On must be recognized once complete, got %d resets", gmReset)
	}
}

func TestMidiFile_GmSystemOn_SplitTwoContinuations(t *testing.T) {
	track := &midiTrack{
		events: [][]byte{
			sysexEvent(0, gmSystemOn[0:2]...),
			escapeEvent(5, gmSystemOn[2:4]...),
			escapeEvent(5, gmSystemOn[4:]...),
			endOfTrackEvent(0),
		},
	}
	mf := buildMidi(t, track)

	if _, gmReset := countTypes(mf); gmReset != 1 {
		t.Fatalf("multi-part GM System On must be recognized, got %d resets", gmReset)
	}
}

func TestMidiFile_GmSystemOn_SplitNeverCompleted(t *testing.T) {
	track := &midiTrack{
		events: [][]byte{
			sysexEvent(0, gmSystemOn[0:3]...),
			endOfTrackEvent(10),
		},
	}
	mf := buildMidi(t, track)

	if _, gmReset := countTypes(mf); gmReset != 0 {
		t.Fatalf("an unfinished SysEx must not trigger a reset, got %d", gmReset)
	}
}

func TestMidiFile_GmSystemOn_SplitExceedsLength(t *testing.T) {
	track := &midiTrack{
		events: [][]byte{
			sysexEvent(0, gmSystemOn[0:3]...),
			// Four more bytes make seven in total, longer than the GM message.
			escapeEvent(5, 0x09, 0x01, 0x00, 0xF7),
			endOfTrackEvent(0),
		},
	}
	mf := buildMidi(t, track)

	if _, gmReset := countTypes(mf); gmReset != 0 {
		t.Fatalf("an over-long split SysEx must not trigger a reset, got %d", gmReset)
	}
}

func TestMidiFile_GmSystemOn_WrongLength(t *testing.T) {
	cases := [][]byte{
		{0xF0, 0x7E, 0x7F, 0x09, 0xF7},             // missing the 0x01
		{0xF0, 0x7E, 0x7F, 0x09, 0x01, 0x00, 0xF7}, // extra payload byte
		{0xF0, 0x7E, 0x7F, 0x09, 0x01},             // no closing 0xF7, nothing follows
		{0xF0},                                     // bare status
		{},                                         // empty payload
	}
	for i, data := range cases {
		track := &midiTrack{
			events: [][]byte{
				sysexEvent(0, data...),
				endOfTrackEvent(0),
			},
		}
		mf := buildMidi(t, track)
		if _, gmReset := countTypes(mf); gmReset != 0 {
			t.Fatalf("case %d: malformed length must not trigger a reset, got %d", i, gmReset)
		}
	}
}

func TestMidiFile_GmSystemOn_WrongDeviceId(t *testing.T) {
	// Same shape as GM System On but addressed to device 0 instead of 7F.
	deviceZero := []byte{0xF0, 0x7E, 0x00, 0x09, 0x01, 0xF7}
	track := &midiTrack{
		events: [][]byte{
			sysexEvent(0, deviceZero...),
			endOfTrackEvent(0),
		},
	}
	mf := buildMidi(t, track)

	if _, gmReset := countTypes(mf); gmReset != 0 {
		t.Fatalf("a non-broadcast device ID must not trigger a reset, got %d", gmReset)
	}
}

func TestMidiFile_OtherSysExIgnored(t *testing.T) {
	// Roland GS reset and Yamaha XG reset are manufacturer-specific.
	gsReset := []byte{0xF0, 0x41, 0x10, 0x42, 0x12, 0x40, 0x00, 0x7F, 0x00, 0x41, 0xF7}
	xgReset := []byte{0xF0, 0x43, 0x10, 0x4C, 0x00, 0x00, 0x7E, 0x00, 0xF7}
	track := &midiTrack{
		events: [][]byte{
			sysexEvent(0, gsReset...),
			sysexEvent(0, xgReset...),
			endOfTrackEvent(0),
		},
	}
	mf := buildMidi(t, track)

	if _, gmReset := countTypes(mf); gmReset != 0 {
		t.Fatalf("manufacturer SysEx must not be treated as GM reset, got %d", gmReset)
	}
}

func TestMidiFile_StandaloneEscapeIgnored(t *testing.T) {
	track := &midiTrack{
		events: [][]byte{
			// An 0xF7 escape event without a preceding 0xF0 SysEx.
			escapeEvent(0, gmSystemOn[1:]...),
			endOfTrackEvent(0),
		},
	}
	mf := buildMidi(t, track)

	if _, gmReset := countTypes(mf); gmReset != 0 {
		t.Fatalf("a standalone escape event must not trigger a reset, got %d", gmReset)
	}
}

func TestMidiFile_SplitInterruptedByChannelEvent(t *testing.T) {
	track := &midiTrack{
		events: [][]byte{
			sysexEvent(0, gmSystemOn[0:3]...),
			// A note on at the same tick sits between the two SysEx parts.
			trackEvent(0, 0x90, 60, 100),
			escapeEvent(0, gmSystemOn[3:]...),
			endOfTrackEvent(0),
		},
	}
	mf := buildMidi(t, track)

	normal, gmReset := countTypes(mf)
	if gmReset != 0 {
		t.Fatalf("an interrupted split SysEx must not trigger a reset, got %d", gmReset)
	}
	if normal != 1 {
		t.Fatalf("the intervening note-on must still be parsed, got %d", normal)
	}
}

func TestMidiFile_SplitInterruptedByMetaEvent(t *testing.T) {
	track := &midiTrack{
		events: [][]byte{
			sysexEvent(0, gmSystemOn[0:3]...),
			// A tempo meta event at the same tick invalidates the pending SysEx.
			trackEvent(0, 0xFF, 0x51, 0x03, 0x07, 0xA1, 0x20),
			escapeEvent(0, gmSystemOn[3:]...),
			endOfTrackEvent(0),
		},
	}
	mf := buildMidi(t, track)

	if _, gmReset := countTypes(mf); gmReset != 0 {
		t.Fatalf("a meta event between the SysEx parts must invalidate it, got %d", gmReset)
	}
}

func TestMidiFile_FirstPartAlreadyTooLong(t *testing.T) {
	long := []byte{0xF0, 0x7E, 0x7F, 0x09, 0x01, 0x00, 0x00}
	track := &midiTrack{
		events: [][]byte{
			sysexEvent(0, long...),
			escapeEvent(0, 0xF7),
			endOfTrackEvent(0),
		},
	}
	mf := buildMidi(t, track)

	if _, gmReset := countTypes(mf); gmReset != 0 {
		t.Fatalf("an over-long first SysEx part must be dropped, got %d", gmReset)
	}
}

func TestMidiFile_ResetOrderingWithinTick(t *testing.T) {
	track := &midiTrack{
		events: [][]byte{
			trackEvent(0, 0xC0, 40),         // program change
			sysexEvent(0, gmSystemOn[:]...), // GM reset
			trackEvent(0, 0x90, 60, 100),    // note on
			endOfTrackEvent(0),
		},
	}
	mf := buildMidi(t, track)

	if len(mf.messages) != 4 {
		t.Fatalf("expected 3 events plus end-of-track marker, got %d", len(mf.messages))
	}
	if mf.messages[0].getMessageType() != msg_Normal || mf.messages[0].command != 0xC0 {
		t.Fatal("program change must be ordered before the reset")
	}
	if mf.messages[1].getMessageType() != msg_GmReset {
		t.Fatal("the GM reset must keep its position within the tick")
	}
	if mf.messages[2].getMessageType() != msg_Normal || mf.messages[2].command != 0x90 {
		t.Fatal("the note-on must be ordered after the reset")
	}
}

func TestMidiFile_RepeatedGmReset(t *testing.T) {
	track := &midiTrack{
		events: [][]byte{
			sysexEvent(0, gmSystemOn[:]...),
			sysexEvent(10, gmSystemOn[:]...),
			sysexEvent(10, gmSystemOn[:]...),
			endOfTrackEvent(0),
		},
	}
	mf := buildMidi(t, track)

	if _, gmReset := countTypes(mf); gmReset != 3 {
		t.Fatalf("each complete GM System On must produce one reset, got %d", gmReset)
	}
}

func TestMidiFile_LegacyEventsUnaffected(t *testing.T) {
	// An ordinary MIDI file with only channel events and a tempo meta event.
	var track midiTrack
	track.events = append(track.events, trackEvent(0, 0xFF, 0x51, 0x03, 0x07, 0xA1, 0x20))
	track.events = append(track.events, trackEvent(0, 0xC0, 5))
	track.events = append(track.events, trackEvent(10, 0x90, 60, 100))
	// Running status (data byte without status) right after a channel event.
	track.events = append(track.events, trackEvent(10, 62, 100))
	track.events = append(track.events, trackEvent(10, 0x80, 60, 0))
	track.events = append(track.events, endOfTrackEvent(10))

	mf := buildMidi(t, &track)

	normal, gmReset := countTypes(mf)
	if gmReset != 0 {
		t.Fatalf("legacy file must not contain resets, got %d", gmReset)
	}
	if normal != 4 {
		t.Fatalf("expected 4 channel messages, got %d", normal)
	}
}
