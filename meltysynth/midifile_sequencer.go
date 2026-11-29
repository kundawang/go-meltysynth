package meltysynth

import (
	"errors"
	"math"
	"time"
)

// loopPhase describes where the marker-based playback currently is.
type loopPhase int

const (
	// phaseFirstPass plays from the beginning of the song to the loop end.
	// It contains the introduction and the first run through the loop region.
	phaseFirstPass loopPhase = iota
	// phaseLoop replays only the loop region.
	phaseLoop
	// phaseTail plays the events after the loop end once, after an explicit
	// exit from a finite loop.
	phaseTail
	// phaseDone has nothing left to play.
	phaseDone
)

type MidiFileSequencer struct {
	synthesizer *Synthesizer
	midiFile    *MidiFile
	loop        bool

	// The playback position in PCM samples relative to iterBase, i.e. the
	// sample where the next Render call starts.
	samplePos int64

	// The absolute song position that corresponds to samplePos zero.
	iterBase int64

	// The relative position of the end of the current phase.
	maxPos int64

	// hasLimit is true when maxPos is meaningful. A one-shot playback has no
	// limit, so the synthesizer keeps sounding after the last event.
	hasLimit bool

	// The index of the next MIDI event to be dispatched.
	msgIndex int32

	// The absolute position of each event, parallel to the messages.
	eventSamples []int64

	// Absolute loop boundaries and song length.
	loopStartSample int64
	loopEndSample   int64
	songEndSample   int64

	// Marker-based looping state.
	loopRange bool
	phase     loopPhase
	playTail  bool
	loopCount int // total number of loop-region plays; <= 0 means infinite
	loopDone  int // number of loop-region plays started so far

	// savedChannels holds the controller state at the loop start of the first
	// pass, so every later loop pass starts from a consistent channel state.
	savedChannels []channelState
	haveSaved     bool

	finished bool
}

func NewMidiFileSequencer(s *Synthesizer) *MidiFileSequencer {
	result := new(MidiFileSequencer)
	result.synthesizer = s
	return result
}

// Play starts playback of the whole MIDI file. When loop is true the file is
// repeated from the beginning indefinitely, preserving the historical
// behaviour of the sequencer.
func (seq *MidiFileSequencer) Play(midiFile *MidiFile, loop bool) {
	seq.play(midiFile, false, 0, 0, loop, 0, false)
}

// PlayLoopRange starts playback using a loop region derived from MIDI markers.
// The first pass plays the song from its beginning up to the loop end, which
// covers the introduction and the first run through the loop region. After
// that only the [loopRange.Start, loopRange.End) interval is replayed.
//
// The loop repeats indefinitely and the tail after the loop end is not played.
// Use PlayLoopRangeWithExit to reach the tail.
func (seq *MidiFileSequencer) PlayLoopRange(midiFile *MidiFile, loopRange LoopRange) {
	seq.playLoop(midiFile, loopRange, 0, false)
}

// PlayLoopRangeWithExit plays the loop region loopCount times in total
// (including the run inside the first pass, so loopCount = 2 means the region
// is heard twice) and then, when exit is true, plays the events after the loop
// end once before finishing.
//
// When loopCount is less than or equal to zero the region repeats indefinitely
// and exit has no effect.
func (seq *MidiFileSequencer) PlayLoopRangeWithExit(midiFile *MidiFile, loopRange LoopRange, loopCount int, exit bool) {
	seq.playLoop(midiFile, loopRange, loopCount, exit)
}

func (seq *MidiFileSequencer) playLoop(midiFile *MidiFile, loopRange LoopRange, loopCount int, exit bool) {
	seq.play(midiFile, true, loopRange.Start, loopRange.End, true, loopCount, exit)
}

// play sets up a playback run. useRange distinguishes marker-range playback
// from the historical whole-song loop, even when the range happens to be zero
// length. An empty or negative range is treated as a one-shot playback of the
// whole file: the song is played once and never repeats.
func (seq *MidiFileSequencer) play(midiFile *MidiFile, useRange bool, loopStart time.Duration, loopEnd time.Duration, loop bool, loopCount int, exit bool) {
	seq.midiFile = midiFile
	seq.loop = loop

	seq.samplePos = 0
	seq.iterBase = 0
	seq.maxPos = 0
	seq.hasLimit = false
	seq.msgIndex = 0

	seq.loopRange = false
	seq.phase = phaseFirstPass
	seq.playTail = false
	seq.loopCount = 0
	seq.loopDone = 0
	seq.savedChannels = nil
	seq.haveSaved = false
	seq.finished = false

	seq.loopStartSample = 0
	seq.loopEndSample = 0
	seq.songEndSample = 0

	sampleRate := int64(seq.synthesizer.SampleRate)
	if sampleRate <= 0 {
		sampleRate = 44100
	}

	msgLength := int32(len(midiFile.messages))
	seq.eventSamples = make([]int64, msgLength)
	for i := int32(0); i < msgLength; i++ {
		seq.eventSamples[i] = durationToSample(midiFile.times[i], sampleRate)
	}
	if msgLength > 0 {
		seq.songEndSample = seq.eventSamples[msgLength-1]
	}

	startSample := durationToSample(loopStart, sampleRate)
	endSample := durationToSample(loopEnd, sampleRate)

	if useRange && loop && endSample > startSample {
		// Marker-range playback: the first pass runs to the loop end, then the
		// region repeats.
		seq.loopRange = true
		seq.loopStartSample = startSample
		seq.loopEndSample = endSample
		seq.loopCount = loopCount
		seq.playTail = exit && loopCount > 0
		seq.hasLimit = true
		seq.maxPos = endSample
		seq.phase = phaseFirstPass
	} else if loop && !useRange && seq.eventSamplesLengthSample() > 0 {
		// Historical whole-song loop.
		seq.songEndSample = seq.eventSamplesLengthSample()
		seq.hasLimit = true
		seq.maxPos = seq.songEndSample
		seq.phase = phaseLoop
	} else {
		// One-shot: play every event, then keep rendering the synthesizer so
		// the release tails are heard, as the sequencer always did.
		seq.hasLimit = false
	}

	seq.synthesizer.Reset()
}

// eventSamplesLengthSample returns the absolute sample position of the end of
// the song, i.e. the position of the last event (normally end of track).
func (seq *MidiFileSequencer) eventSamplesLengthSample() int64 {
	if len(seq.eventSamples) == 0 {
		return 0
	}
	return seq.eventSamples[len(seq.eventSamples)-1]
}

// LoopRangeError is returned when the requested markers cannot be resolved to
// a usable region.
type LoopRangeError struct {
	LoopStartMarker string
	LoopEndMarker   string

	Err error
}

func (e *LoopRangeError) Error() string {
	return e.Err.Error()
}

func (e *LoopRangeError) Unwrap() error {
	return e.Err
}

// PlayLoopRangeFromMarkers resolves the loop region from the marker texts and
// starts playback. When the markers cannot be resolved the sequencer keeps its
// previous state and the returned error describes the missing or invalid
// marker.
func (seq *MidiFileSequencer) PlayLoopRangeFromMarkers(midiFile *MidiFile, loopStartMarker string, loopEndMarker string) error {
	loopRange, err := resolveLoopRange(midiFile, loopStartMarker, loopEndMarker)
	if err != nil {
		return err
	}
	seq.PlayLoopRange(midiFile, loopRange)
	return nil
}

// PlayLoopRangeFromMarkersWithExit is PlayLoopRangeFromMarkers combined with
// the explicit exit behaviour of PlayLoopRangeWithExit.
func (seq *MidiFileSequencer) PlayLoopRangeFromMarkersWithExit(midiFile *MidiFile, loopStartMarker string, loopEndMarker string, loopCount int, exit bool) error {
	loopRange, err := resolveLoopRange(midiFile, loopStartMarker, loopEndMarker)
	if err != nil {
		return err
	}
	seq.PlayLoopRangeWithExit(midiFile, loopRange, loopCount, exit)
	return nil
}

func resolveLoopRange(midiFile *MidiFile, loopStartMarker string, loopEndMarker string) (LoopRange, error) {
	loopRange, ok, err := midiFile.GetLoopRange(loopStartMarker, loopEndMarker)
	if ok {
		return loopRange, nil
	}
	if err == nil {
		err = errors.New("the loop range is invalid")
	}
	return LoopRange{}, &LoopRangeError{
		LoopStartMarker: loopStartMarker,
		LoopEndMarker:   loopEndMarker,
		Err:             err,
	}
}

func (seq *MidiFileSequencer) Stop() {
	seq.midiFile = nil
	seq.loop = false
	seq.loopRange = false
	seq.playTail = false
	seq.hasLimit = false
	seq.finished = false
	seq.phase = phaseDone

	seq.synthesizer.Reset()
}

func (seq *MidiFileSequencer) Render(left []float32, right []float32) {
	length := int64(len(left))
	if length == 0 {
		return
	}

	if seq.midiFile == nil || seq.finished {
		// No song loaded, or the song is over: fall through to the plain
		// synthesizer. This keeps the release tails audible and matches the
		// historical behaviour for a stopped sequencer.
		seq.synthesizer.Render(left, right)
		return
	}

	msgLength := int32(len(seq.midiFile.messages))
	blockSize := int64(seq.synthesizer.BlockSize)
	if blockSize <= 0 {
		blockSize = 1
	}

	var wrote int64
	for wrote < length {
		// Reaching the end of a phase is handled first. This guarantees that
		// every iteration produces at least one sample, so a boundary cannot
		// reduce the chunk length to zero and stall the loop.
		if seq.hasLimit && seq.samplePos >= seq.maxPos {
			seq.advancePhase()
		}

		if seq.finished {
			seq.synthesizer.Render(left[wrote:], right[wrote:])
			return
		}

		blockOffset := int32(seq.samplePos % blockSize)

		// At the start of a synthesizer block, dispatch every event that
		// belongs to this block. Note-on events carry their exact offset inside
		// the block so a note sounds at the exact PCM sample; events sharing a
		// sample keep their stable file order.
		if blockOffset == 0 {
			seq.dispatchBlockEvents(msgLength, blockSize)
			seq.synthesizer.renderBlockAt()
		}

		chunkEnd := length - wrote
		if remaining := blockSize - int64(blockOffset); remaining < chunkEnd {
			chunkEnd = remaining
		}
		if seq.hasLimit {
			if toBoundary := seq.maxPos - seq.samplePos; toBoundary < chunkEnd {
				chunkEnd = toBoundary
			}
		}
		if chunkEnd <= 0 {
			chunkEnd = 1
		}
		seq.synthesizer.readBlockRange(blockOffset, int32(chunkEnd),
			left[wrote:wrote+chunkEnd], right[wrote:wrote+chunkEnd])

		wrote += chunkEnd
		seq.samplePos += chunkEnd
	}
}

// advancePhase is called when the current phase reached its end. It decides
// whether to start another loop pass, play the tail or stop.
func (seq *MidiFileSequencer) advancePhase() {
	if !seq.loopRange {
		// Historical whole-song loop: every pass restarts at the beginning.
		if seq.songEndSample <= 0 {
			seq.finished = true
			return
		}
		// An event landing exactly on the end of the song is not dispatched by
		// the block loop, which stops one sample before the end, so flush it
		// before cutting anything that straddles the boundary.
		seq.flushEventsAt(seq.songEndSample)
		seq.synthesizer.forceReleaseStraddling()
		seq.samplePos = 0
		seq.iterBase = 0
		seq.msgIndex = 0
		seq.synthesizer.invalidateBlock()
		return
	}

	// A loop boundary is exclusive: events at the loop end, such as the note
	// that begins the tail, belong to the part after the loop and are not
	// flushed here. Only the tail end flushes its final event.
	if seq.phase == phaseTail {
		seq.flushEventsAt(seq.iterBase + seq.maxPos)
	}

	switch seq.phase {
	case phaseFirstPass:
		// The first pass already played the loop region once.
		seq.loopDone = 1
		seq.startLoopOrTail()

	case phaseLoop:
		seq.loopDone++
		seq.startLoopOrTail()

	case phaseTail:
		seq.finished = true

	default:
		seq.finished = true
	}

	if seq.finished {
		// The last pass reached the loop end without a tail. Apply the events
		// that coincide with the very end (for example a final note-off) so
		// they are not silently dropped, while the events after the loop end
		// stay beyond the region and are intentionally not played.
		seq.flushEventsAt(seq.iterBase + seq.maxPos)
	}
}

func (seq *MidiFileSequencer) startLoopOrTail() {
	if seq.loopCount <= 0 || seq.loopDone < seq.loopCount {
		// Another run through the loop region.
		seq.phase = phaseLoop
		seq.iterBase = seq.loopStartSample
		seq.samplePos = 0
		seq.maxPos = seq.loopEndSample - seq.loopStartSample
		seq.msgIndex = seq.firstEventAtOrAfter(seq.loopStartSample)
		seq.synthesizer.invalidateBlock()
		// A loop boundary is a musical restart: any note still sounding after
		// the events up to the loop end is cut even when the hold pedal is down,
		// and the channel state is restored to what it was at the loop start so
		// the repeated region cannot inherit an unfinished controller state.
		seq.synthesizer.forceReleaseStraddling()
		seq.restoreChannelState()
		return
	}

	if seq.playTail && seq.songEndSample > seq.loopEndSample {
		// Play the tail after the loop end once. The tail starts its own
		// segment so the synthesizer block grid is aligned to it and events
		// exactly at the loop end are not lost at a block boundary.
		seq.phase = phaseTail
		seq.iterBase = seq.loopEndSample
		seq.samplePos = 0
		seq.maxPos = seq.songEndSample - seq.loopEndSample
		seq.msgIndex = seq.firstEventAtOrAfter(seq.loopEndSample)
		seq.synthesizer.invalidateBlock()
		seq.synthesizer.forceReleaseStraddling()
		return
	}

	seq.finished = true
}

// flushEventsAt dispatches every still-pending normal event whose absolute
// position is at or before the given sample. It is used at a segment boundary
// for events that coincide exactly with the end of the segment.
func (seq *MidiFileSequencer) flushEventsAt(absolute int64) {
	msgLength := int32(len(seq.midiFile.messages))
	for seq.msgIndex < msgLength {
		if seq.eventSamples[seq.msgIndex] > absolute {
			break
		}
		msg := seq.midiFile.messages[seq.msgIndex]
		if msg.getMessageType() == msg_Normal {
			seq.synthesizer.ProcessMidiMessage(int32(msg.channel), int32(msg.command), int32(msg.data1), int32(msg.data2))
		}
		seq.msgIndex++
	}
}

// saveChannelState snapshots the controller state of every channel at the
// moment the first pass reaches the loop start.
func (seq *MidiFileSequencer) saveChannelState() {
	seq.savedChannels = make([]channelState, len(seq.synthesizer.channels))
	for i, ch := range seq.synthesizer.channels {
		seq.savedChannels[i] = ch.snapshotState()
	}
	seq.haveSaved = true
}

// restoreChannelState reapplies the controller state captured at the loop
// start and clears transient performance state (RPN editing and pitch bend)
// so a loop pass cannot inherit an unfinished controller sequence.
func (seq *MidiFileSequencer) restoreChannelState() {
	if !seq.haveSaved || len(seq.savedChannels) != len(seq.synthesizer.channels) {
		return
	}
	for i, ch := range seq.synthesizer.channels {
		ch.restoreState(seq.savedChannels[i])
		ch.rpn = -1
	}
}

// firstEventAtOrAfter returns the index of the first event whose absolute
// sample position is at or after the given sample.
func (seq *MidiFileSequencer) firstEventAtOrAfter(sample int64) int32 {
	low := int32(0)
	high := int32(len(seq.eventSamples))
	for low < high {
		mid := (low + high) / 2
		if seq.eventSamples[mid] < sample {
			low = mid + 1
		} else {
			high = mid
		}
	}
	return low
}

// dispatchBlockEvents sends every event whose position relative to the current
// iteration falls inside the block beginning at the current block-aligned
// samplePos.
func (seq *MidiFileSequencer) dispatchBlockEvents(msgLength int32, blockSize int64) {
	blockStart := seq.samplePos
	blockEnd := blockStart + blockSize

	if seq.hasLimit && blockEnd > seq.maxPos {
		blockEnd = seq.maxPos
	}

	for seq.msgIndex < msgLength {
		absolute := seq.eventSamples[seq.msgIndex]
		eventSample := absolute - seq.iterBase
		if eventSample < blockStart {
			// Events before the current iteration were already skipped by
			// positioning msgIndex, but guard against rounding at the edge.
			seq.msgIndex++
			continue
		}
		if eventSample >= blockEnd {
			break
		}

		// Snapshot the channel state just before the first event at or after
		// the loop start, so every later loop pass can be re-entered with the
		// controller state the loop region expects.
		if seq.loopRange && !seq.haveSaved && absolute >= seq.loopStartSample {
			seq.saveChannelState()
		}

		offset := int32(eventSample - blockStart)
		if offset < 0 {
			offset = 0
		}
		seq.synthesizer.setNoteBlockOffset(offset)

		msg := seq.midiFile.messages[seq.msgIndex]
		if msg.getMessageType() == msg_Normal {
			seq.synthesizer.ProcessMidiMessage(int32(msg.channel), int32(msg.command), int32(msg.data1), int32(msg.data2))
		}
		seq.msgIndex++
	}

	seq.synthesizer.setNoteBlockOffset(0)
}

// durationToSample converts a MIDI timestamp to the number of PCM samples
// elapsed since the beginning of the song. The conversion is done in floating
// point and rounded to the nearest sample, safely handling extremely long
// durations.
func durationToSample(d time.Duration, sampleRate int64) int64 {
	samples := float64(d) * float64(sampleRate) / float64(time.Second)
	samples = math.Round(samples)
	if samples < 0 {
		return 0
	}
	if samples > float64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(samples)
}
