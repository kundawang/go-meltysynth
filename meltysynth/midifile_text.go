package meltysynth

import (
	"errors"
	"io"
	"sort"
	"time"
	"unicode/utf8"
)

// MidiTextKind distinguishes ordinary text meta events from lyric meta events.
type MidiTextKind int

const (
	// MidiTextKindText is an ordinary MIDI text event (meta event type 0x01).
	MidiTextKindText MidiTextKind = iota
	// MidiTextKindLyric is a lyric event (meta event type 0x05), as used for
	// karaoke-style lyric display.
	MidiTextKindLyric
)

func (kind MidiTextKind) String() string {
	if kind == MidiTextKindLyric {
		return "lyric"
	}
	return "text"
}

const (
	metaEventText  byte = 0x01
	metaEventLyric byte = 0x05
)

// MidiTextEvent is a text or lyric meta event resolved to playback time.
//
// Events are returned in playback order: by absolute tick, then by source
// track index, then by their original order within the track. That ordering
// makes multiple events assigned to the same tick deterministic.
//
// Text encoding policy: Raw always holds the original payload bytes exactly as
// stored in the file. Text holds the payload decoded as UTF-8, and is only
// populated when the payload is valid UTF-8; UTF8Valid reports which case
// applies. Invalid UTF-8 bytes are therefore preserved (in Raw) and reported
// (via UTF8Valid) rather than dropped or replaced. An empty payload is valid
// UTF-8; it is reported as an event whose Text is empty, not silently skipped.
//
// A truncated text/lyric payload makes NewMidiFile fail with an error; no
// partial event is exposed.
type MidiTextEvent struct {
	// Time is the playback time of the event, derived from the absolute tick
	// and the tempo map (including tempo changes on other tracks).
	Time time.Duration
	// Tick is the absolute tick of the event within the MIDI file.
	Tick int32
	// Track is the zero-based index of the track that contained the event.
	Track int
	// Kind reports whether this was a lyric (0x05) or ordinary text (0x01)
	// meta event.
	Kind MidiTextKind
	// Text is the payload decoded as UTF-8. It is empty when UTF8Valid is
	// false, and may legitimately be empty for a valid empty payload.
	Text string
	// Raw is the original payload bytes, unmodified.
	Raw []byte
	// UTF8Valid reports whether Raw is valid UTF-8 (and thus whether Text was
	// populated).
	UTF8Valid bool
}

// tempoPoint records the tempo in effect from a given tick onward, together
// with the playback time that the main event merge reached at that tick.
type tempoPoint struct {
	tick  int32
	time  time.Duration
	tempo float64 // beats per minute
}

func newTextEvent(track int, tick int32, kind MidiTextKind, data []byte) MidiTextEvent {
	event := MidiTextEvent{
		Tick:      tick,
		Track:     track,
		Kind:      kind,
		UTF8Valid: utf8.Valid(data),
	}
	if len(data) > 0 {
		event.Raw = make([]byte, len(data))
		copy(event.Raw, data)
	}
	if event.UTF8Valid {
		event.Text = string(data)
	}
	return event
}

func readMetaData(r io.Reader) ([]byte, error) {
	size, err := readIntVariableLength(r)
	if err != nil {
		return nil, err
	}
	if size < 0 {
		return nil, errors.New("the meta event data has an invalid size")
	}

	data := make([]byte, size)
	n, err := r.Read(data)
	if err != nil {
		return nil, err
	}
	if n != int(size) {
		return nil, errors.New("failed to read the meta event data")
	}

	return data, nil
}

// sortTextEvents orders text events by tick, then track. The sort is stable so
// events that share a tick and a track keep their original order.
func sortTextEvents(events []MidiTextEvent) {
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].Tick != events[j].Tick {
			return events[i].Tick < events[j].Tick
		}
		return events[i].Track < events[j].Track
	})
}

// ticksToDuration uses the same arithmetic as mergeTracks so text events
// resolve to exactly the timestamps the sequencer uses for playback.
func ticksToDuration(ticks int32, tempo float64, resolution int16) time.Duration {
	return time.Duration(float64(time.Second) * (60.0 / (float64(resolution) * tempo) * float64(ticks)))
}

// assignTextEventTimes converts absolute ticks to playback time using the
// tempo map produced by mergeTracks. The base time of each tempo point is the
// exact time the playback merge reached at that tick, so an event sharing a
// tick with a tempo change gets the same time the sequencer will use.
func assignTextEventTimes(events []MidiTextEvent, tempoPoints []tempoPoint, resolution int16) {
	for i := range events {
		tick := events[i].Tick
		index := sort.Search(len(tempoPoints), func(j int) bool {
			return tempoPoints[j].tick > tick
		}) - 1
		point := tempoPoints[index]
		events[i].Time = point.time + ticksToDuration(tick-point.tick, point.tempo, resolution)
	}
}

// GetTextEvents returns all text (0x01) and lyric (0x05) meta events, ordered
// by playback time. The returned slice is a copy; mutating it, including the
// Raw bytes, does not affect the MidiFile or its playback.
func (mf *MidiFile) GetTextEvents() []MidiTextEvent {
	result := make([]MidiTextEvent, len(mf.textEvents))
	for i, event := range mf.textEvents {
		result[i] = event
		if len(event.Raw) > 0 {
			result[i].Raw = make([]byte, len(event.Raw))
			copy(result[i].Raw, event.Raw)
		}
	}
	return result
}

// GetLyricEvents returns only lyric (0x05) meta events, in playback order.
// The returned slice is a copy, as with GetTextEvents.
func (mf *MidiFile) GetLyricEvents() []MidiTextEvent {
	result := make([]MidiTextEvent, 0, len(mf.textEvents))
	for _, event := range mf.textEvents {
		if event.Kind != MidiTextKindLyric {
			continue
		}
		copied := event
		if len(event.Raw) > 0 {
			copied.Raw = make([]byte, len(event.Raw))
			copy(copied.Raw, event.Raw)
		}
		result = append(result, copied)
	}
	return result
}
