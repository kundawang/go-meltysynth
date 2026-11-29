package meltysynth

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"time"
)

const (
	msg_Normal      byte = 0
	msg_TempoChange byte = 252
	msg_EndOfTrack  byte = 255
)

type message struct {
	channel byte
	command byte
	data1   byte
	data2   byte
}

// MidiMarker is a marker meta event (FF 06) found in a MIDI file. Ticks is the
// absolute tick position within the source track and Time is the playback
// position on the file's real tempo timeline. Track is the zero-based index of
// the track the marker came from.
type MidiMarker struct {
	Text  string
	Ticks int32
	Time  time.Duration
	Track int
}

type MidiFile struct {
	messages []message
	times    []time.Duration

	// markers are all marker meta events, sorted by time and, for markers that
	// share a time, by track and then by their order inside the track.
	markers []MidiMarker
}

func newMessage(channel byte, command byte, data1 byte, data2 byte) message {
	var result message
	result.channel = channel
	result.command = command
	result.data1 = data1
	result.data2 = data2
	return result
}

func common2b(status byte, data1 byte) message {
	channel := status & 0x0F
	command := status & 0xF0
	data2 := byte(0)
	return newMessage(channel, command, data1, data2)
}

func common3b(status byte, data1 byte, data2 byte) message {
	channel := status & 0x0F
	command := status & 0xF0
	return newMessage(channel, command, data1, data2)
}

func tempoChange(tempo int32) message {
	command := byte(tempo >> 16)
	data1 := byte(tempo >> 8)
	data2 := byte(tempo)
	return newMessage(msg_TempoChange, command, data1, data2)
}

func endOfTrack() message {
	return newMessage(msg_EndOfTrack, 0, 0, 0)
}

func (message message) getMessageType() byte {
	switch message.channel {
	case msg_TempoChange:
		return msg_TempoChange
	case msg_EndOfTrack:
		return msg_EndOfTrack
	default:
		return msg_Normal
	}
}

func (message message) getTempo() float64 {
	return 60000000.0 / float64((int32(message.command)<<16)|(int32(message.data1)<<8)|int32(message.data2))
}

func NewMidiFile(r io.Reader) (*MidiFile, error) {
	var err error

	chunkType, err := readFourCC(r)
	if err != nil {
		return nil, err
	}
	if chunkType != "MThd" {
		return nil, fmt.Errorf(`the chunk type must be "MThd", but was %q`, chunkType)
	}

	var size int32
	err = binary.Read(r, binary.BigEndian, &size)
	if err != nil {
		return nil, err
	}
	if size != 6 {
		return nil, errors.New("the mthd chunk has invalid data")
	}

	var format int16
	err = binary.Read(r, binary.BigEndian, &format)
	if err != nil {
		return nil, err
	}
	if !(format == 0 || format == 1) {
		return nil, fmt.Errorf("the format %d is not supported", format)
	}

	var trackCount int16
	err = binary.Read(r, binary.BigEndian, &trackCount)
	if err != nil {
		return nil, err
	}

	var resolution int16
	err = binary.Read(r, binary.BigEndian, &resolution)
	if err != nil {
		return nil, err
	}

	messageLists := make([][]message, trackCount)
	tickLists := make([][]int32, trackCount)
	markerLists := make([][]MidiMarker, trackCount)
	for i := int16(0); i < trackCount; i++ {
		messageList, tickList, markerList, err := readTrack(r, int(i))
		if err != nil {
			return nil, err
		}
		messageLists[i] = messageList
		tickLists[i] = tickList
		markerLists[i] = markerList
	}

	messages, times, markers := mergeTracks(messageLists, tickLists, markerLists, resolution)

	result := new(MidiFile)
	result.messages = messages
	result.times = times
	result.markers = markers

	return result, nil
}

func readTrack(r io.Reader, trackIndex int) ([]message, []int32, []MidiMarker, error) {
	var n int
	var err error

	chunkType, err := readFourCC(r)
	if err != nil {
		return nil, nil, nil, err
	}
	if chunkType != "MTrk" {
		return nil, nil, nil, fmt.Errorf(`the chunk type must be "MTrk", but was %q`, chunkType)
	}

	r.Read(make([]byte, 4))

	messages := make([]message, 0, 300)
	ticks := make([]int32, 0, 300)
	markers := make([]MidiMarker, 0, 4)

	var tick int32
	var lastStatus byte

	for {
		delta, err := readIntVariableLength(r)
		if err != nil {
			return nil, nil, nil, err
		}

		var first byte
		err = binary.Read(r, binary.LittleEndian, &first)
		if err != nil {
			return nil, nil, nil, err
		}

		tick += delta

		if (first & 128) == 0 {
			command := lastStatus & 0xF0
			if command == 0xC0 || command == 0xD0 {
				messages = append(messages, common2b(lastStatus, first))
				ticks = append(ticks, tick)
			} else {
				var data2 byte
				err = binary.Read(r, binary.LittleEndian, &data2)
				if err != nil {
					return nil, nil, nil, err
				}
				messages = append(messages, common3b(lastStatus, first, data2))
				ticks = append(ticks, tick)
			}

			continue
		}

		switch first {
		case 0xF0: // System Exclusive
			err = discardData(r)
			if err != nil {
				return nil, nil, nil, err
			}

		case 0xF7: // System Exclusive
			err = discardData(r)
			if err != nil {
				return nil, nil, nil, err
			}

		case 0xFF: // Meta Event
			var metaEvent byte
			err = binary.Read(r, binary.LittleEndian, &metaEvent)
			if err != nil {
				return nil, nil, nil, err
			}
			switch metaEvent {
			case 0x2F: // End of Track
				n, err = r.Read(make([]byte, 1))
				if err != nil {
					return nil, nil, nil, err
				}
				if n != 1 {
					return nil, nil, nil, err
				}
				messages = append(messages, endOfTrack())
				ticks = append(ticks, tick)
				return messages, ticks, markers, nil

			case 0x51: // Tempo
				var tempo int32
				tempo, err = readTempo(r)
				if err != nil {
					return nil, nil, nil, err
				}
				messages = append(messages, tempoChange(tempo))
				ticks = append(ticks, tick)

			case 0x06: // Marker
				var text string
				text, err = readMetaText(r)
				if err != nil {
					return nil, nil, nil, err
				}
				markers = append(markers, MidiMarker{Text: text, Ticks: tick, Track: trackIndex})

			default:
				err = discardData(r)
				if err != nil {
					return nil, nil, nil, err
				}
			}

		default:
			command := first & 0xF0
			if command == 0xC0 || command == 0xD0 {
				var data1 byte
				err = binary.Read(r, binary.LittleEndian, &data1)
				if err != nil {
					return nil, nil, nil, err
				}
				messages = append(messages, common2b(first, data1))
				ticks = append(ticks, tick)
			} else {
				var data1 byte
				err = binary.Read(r, binary.LittleEndian, &data1)
				if err != nil {
					return nil, nil, nil, err
				}
				var data2 byte
				err = binary.Read(r, binary.LittleEndian, &data2)
				if err != nil {
					return nil, nil, nil, err
				}
				messages = append(messages, common3b(first, data1, data2))
				ticks = append(ticks, tick)
			}
		}

		lastStatus = first
	}
}

// mergeTracks merges the events and the markers of every track into a single
// tick-ordered stream. Playback events and markers are timed by the same
// incremental conversion and the same tempo changes, so a marker and an event
// that share a tick are guaranteed to land on exactly the same time.
//
// Ties are resolved deterministically: among tracks, the lower track index
// comes first; within a track, the original file order is preserved. Messages
// are preferred over markers at the same tick, which keeps the relative order
// of the playback events identical to the previous behaviour.
func mergeTracks(messageLists [][]message, tickLists [][]int32, markerLists [][]MidiMarker, resolution int16) ([]message, []time.Duration, []MidiMarker) {
	mergedMessages := make([]message, 0, 1000)
	mergedTimes := make([]time.Duration, 0, 1000)
	mergedMarkers := make([]MidiMarker, 0, 16)

	trackCount := len(tickLists)
	messageIndices := make([]int, trackCount)
	markerIndices := make([]int, trackCount)

	currentTick := int32(0)
	currentTime := time.Duration(0)

	tempo := float64(120)

	for {
		minTick := int32(math.MaxInt32)
		minTrack := -1
		isMarker := false

		for ch := 0; ch < trackCount; ch++ {
			if messageIndices[ch] < len(tickLists[ch]) {
				tick := tickLists[ch][messageIndices[ch]]
				if tick < minTick {
					minTick = tick
					minTrack = ch
					isMarker = false
				}
			}
			if markerIndices[ch] < len(markerLists[ch]) {
				tick := markerLists[ch][markerIndices[ch]].Ticks
				if tick < minTick {
					minTick = tick
					minTrack = ch
					isMarker = true
				}
			}
		}

		if minTrack == -1 {
			break
		}

		deltaTick := minTick - currentTick
		deltaTime := time.Duration(float64(time.Second) * (60.0 / (float64(resolution) * tempo) * float64(deltaTick)))

		currentTick = minTick
		currentTime += deltaTime

		if isMarker {
			marker := markerLists[minTrack][markerIndices[minTrack]]
			marker.Time = currentTime
			mergedMarkers = append(mergedMarkers, marker)
			markerIndices[minTrack]++
		} else {
			message := messageLists[minTrack][messageIndices[minTrack]]
			if message.getMessageType() == msg_TempoChange {
				tempo = message.getTempo()
			} else {
				mergedMessages = append(mergedMessages, message)
				mergedTimes = append(mergedTimes, currentTime)
			}
			messageIndices[minTrack]++
		}
	}

	return mergedMessages, mergedTimes, mergedMarkers
}

func readTempo(r io.Reader) (int32, error) {
	size, err := readIntVariableLength(r)
	if err != nil {
		return 0, err
	}
	if size != 3 {
		return 0, errors.New("failed to read the tempo value")
	}

	var bs [3]byte
	n, err := r.Read(bs[:])
	if err != nil {
		return 0, err
	}
	if n != 3 {
		return 0, errors.New("failed to read the tempo value")
	}

	b1 := bs[0]
	b2 := bs[1]
	b3 := bs[2]
	return (int32(b1) << 16) | (int32(b2) << 8) | int32(b3), nil
}

// readMetaText reads the payload of a text-like meta event (marker, text,
// lyric and so on). The payload is returned as raw bytes interpreted as a
// UTF-8 string; invalid sequences are preserved losslessly as-is.
func readMetaText(r io.Reader) (string, error) {
	size, err := readIntVariableLength(r)
	if err != nil {
		return "", err
	}
	data := make([]byte, size)
	n, err := io.ReadFull(r, data)
	if err != nil {
		return "", err
	}
	if n != int(size) {
		return "", errors.New("failed to read the meta event data")
	}

	return string(data), nil
}

func discardData(r io.Reader) error {
	size, err := readIntVariableLength(r)
	if err != nil {
		return err
	}

	n, err := r.Read(make([]byte, size))
	if err != nil {
		return err
	}
	if n != int(size) {
		return errors.New("failed to read the data")
	}

	return nil
}

func (mf *MidiFile) GetLength() time.Duration {
	if len(mf.times) == 0 {
		return 0
	}
	return mf.times[len(mf.times)-1]
}

// GetMarkers returns a copy of every marker meta event in the file, ordered by
// time and, for markers that share a time, by track and file order. The time
// of each marker is on the same tempo timeline as the playback events.
func (mf *MidiFile) GetMarkers() []MidiMarker {
	markers := make([]MidiMarker, len(mf.markers))
	copy(markers, mf.markers)
	return markers
}

// LoopRange is a playback region expressed as a half-open time interval
// [Start, End) on the file's tempo timeline. LoopStart/EndMarker are the
// marker texts the range was derived from, when it came from markers.
type LoopRange struct {
	Start time.Duration
	End   time.Duration

	LoopStartMarker string
	LoopEndMarker   string
}

// GetLoopRange locates a loop region from two marker texts. The first marker
// whose text equals loopStartMarker and the first marker whose text equals
// loopEndMarker are used; both are looked up case-sensitively. The end marker
// may appear on a different track than the start marker.
//
// An ok result is returned only when both markers are found and the end is
// strictly after the start. A missing marker, a marker pair in the wrong order
// and an empty region are reported through the error and ok is false.
func (mf *MidiFile) GetLoopRange(loopStartMarker string, loopEndMarker string) (LoopRange, bool, error) {
	var result LoopRange
	result.LoopStartMarker = loopStartMarker
	result.LoopEndMarker = loopEndMarker

	var startMarker, endMarker *MidiMarker
	for i := range mf.markers {
		marker := &mf.markers[i]
		if startMarker == nil && marker.Text == loopStartMarker {
			startMarker = marker
		}
		if endMarker == nil && marker.Text == loopEndMarker {
			endMarker = marker
		}
		if startMarker != nil && endMarker != nil {
			break
		}
	}

	if startMarker == nil {
		return result, false, fmt.Errorf("loop start marker %q was not found", loopStartMarker)
	}
	if endMarker == nil {
		return result, false, fmt.Errorf("loop end marker %q was not found", loopEndMarker)
	}

	result.Start = startMarker.Time
	result.End = endMarker.Time

	if result.End <= result.Start {
		return result, false, fmt.Errorf("loop end marker %q is not after loop start marker %q", loopEndMarker, loopStartMarker)
	}

	return result, true, nil
}
