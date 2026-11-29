package meltysynth

import (
	"testing"
)

func newTestSynthesizer(t *testing.T) *Synthesizer {
	t.Helper()
	soundFont := loadGM(t)
	settings := NewSynthesizerSettings(44100)
	s, err := NewSynthesizer(soundFont, settings)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func renderBlocks(s *Synthesizer, blocks int) {
	left := make([]float32, s.BlockSize)
	right := make([]float32, s.BlockSize)
	for i := 0; i < blocks; i++ {
		s.Render(left, right)
	}
}

// TestSynthesizer_ProcessSysEx_GmReset follows the acceptance scenario:
// change the program and controllers, start a sustained note, then send the
// fixed GM System On bytes and verify the old voices stop and a new note
// runs on the default channel state.
func TestSynthesizer_ProcessSysEx_GmReset(t *testing.T) {
	s := newTestSynthesizer(t)
	ch := int32(0)

	// Dirty the channel state: program, bank, controllers, pedal and pitch bend.
	s.ProcessMidiMessage(ch, 0xB0, 0x00, 42)  // bank select
	s.ProcessMidiMessage(ch, 0xC0, 40, 0)     // program change to violin
	s.ProcessMidiMessage(ch, 0xB0, 0x07, 30)  // volume
	s.ProcessMidiMessage(ch, 0xB0, 0x0A, 20)  // pan
	s.ProcessMidiMessage(ch, 0xB0, 0x40, 127) // hold pedal down
	s.ProcessMidiMessage(ch, 0xE0, 0, 127)    // pitch bend

	// Start a note and let it become an active voice.
	s.NoteOn(ch, 60, 100)
	renderBlocks(s, 4)
	if s.voices.activeVoiceCount == 0 {
		t.Fatal("expected a sounding voice before the reset")
	}

	// Send the fixed standard GM System On bytes.
	s.ProcessSysEx(gmSystemOn[:])

	// All sounding voices must have been stopped.
	if s.voices.activeVoiceCount != 0 {
		t.Fatalf("GM reset must stop all voices, got %d active", s.voices.activeVoiceCount)
	}

	// Every channel must be back to its default state.
	for i, c := range s.channels {
		if c.patchNumber != 0 {
			t.Fatalf("channel %d: patch must reset to 0, got %d", i, c.patchNumber)
		}
		wantBank := int32(0)
		if c.isPercussionChannel {
			wantBank = 128
		}
		if c.bankNumber != wantBank {
			t.Fatalf("channel %d: bank must reset to %d, got %d", i, wantBank, c.bankNumber)
		}
		if c.holdPedal {
			t.Fatalf("channel %d: hold pedal must be released", i)
		}
		if c.volume != 100<<7 || c.pan != 64<<7 || c.expression != 127<<7 {
			t.Fatalf("channel %d: controllers must return to defaults", i)
		}
		if c.pitchBend != 0 {
			t.Fatalf("channel %d: pitch bend must return to zero, got %v", i, c.pitchBend)
		}
	}

	// A new note must run on the default channel state.
	s.NoteOn(ch, 64, 100)
	renderBlocks(s, 2)
	if s.voices.activeVoiceCount == 0 {
		t.Fatal("expected a new voice after the reset")
	}
	voice := s.voices.voices[0]
	if voice.channel != ch || voice.key != 64 {
		t.Fatalf("new voice must belong to the reset channel, got channel %d key %d", voice.channel, voice.key)
	}
	if s.channels[ch].patchNumber != 0 {
		t.Fatalf("new note must use the default program, got patch %d", s.channels[ch].patchNumber)
	}
}

func TestSynthesizer_ProcessSysEx_OnlyStandardGmOn(t *testing.T) {
	s := newTestSynthesizer(t)
	ch := int32(0)

	s.ProcessMidiMessage(ch, 0xC0, 40, 0) // program change
	s.NoteOn(ch, 60, 100)
	renderBlocks(s, 2)
	voicesBefore := s.voices.activeVoiceCount
	if voicesBefore == 0 {
		t.Fatal("expected a sounding voice")
	}

	// Manufacturer-specific and look-alike messages must do nothing.
	s.ProcessSysEx([]byte{0xF0, 0x41, 0x10, 0x42, 0x12, 0x40, 0x00, 0x7F, 0x00, 0x41, 0xF7}) // GS
	s.ProcessSysEx([]byte{0xF0, 0x43, 0x10, 0x4C, 0x00, 0x00, 0x7E, 0x00, 0xF7})             // XG
	s.ProcessSysEx([]byte{0xF0, 0x7E, 0x00, 0x09, 0x01, 0xF7})                               // device ID 0
	s.ProcessSysEx([]byte{0xF0, 0x7E, 0x7F, 0x09, 0x01})                                     // truncated
	s.ProcessSysEx(nil)

	if s.voices.activeVoiceCount != voicesBefore {
		t.Fatal("non-GM SysEx must not stop any voices")
	}
	if s.channels[ch].patchNumber != 40 {
		t.Fatal("non-GM SysEx must not change the program")
	}

	// The real message still resets.
	s.ProcessSysEx(gmSystemOn[:])
	if s.voices.activeVoiceCount != 0 {
		t.Fatal("standard GM System On must stop all voices")
	}
	if s.channels[ch].patchNumber != 0 {
		t.Fatal("standard GM System On must reset the program")
	}
}

func TestSynthesizer_ProcessSysEx_RepeatedResetIsDeterministic(t *testing.T) {
	s := newTestSynthesizer(t)

	for i := 0; i < 3; i++ {
		s.ProcessMidiMessage(3, 0xC0, 17, 0)
		s.ProcessMidiMessage(3, 0xB0, 0x40, 127)
		s.NoteOn(3, 70, 100)
		renderBlocks(s, 1)

		s.ProcessSysEx(gmSystemOn[:])

		if s.voices.activeVoiceCount != 0 {
			t.Fatalf("reset %d: all voices must be stopped, got %d", i, s.voices.activeVoiceCount)
		}
		c := s.channels[3]
		if c.patchNumber != 0 || c.holdPedal || c.bankNumber != 0 {
			t.Fatalf("reset %d: channel must return to the default state", i)
		}
	}
}

// TestMidiFileSequencer_GmReset verifies that a GM System On SysEx read from
// a file drives the same reset behavior through the playback path.
func TestMidiFileSequencer_GmReset(t *testing.T) {
	s := newTestSynthesizer(t)

	var track midiTrack
	track.events = append(track.events, trackEvent(0, 0xC0, 40))        // program change
	track.events = append(track.events, trackEvent(0, 0xB0, 0x40, 127)) // hold pedal
	track.events = append(track.events, trackEvent(0, 0x90, 60, 100))   // sustained note
	track.events = append(track.events, sysexEvent(480, gmSystemOn[:]...))
	track.events = append(track.events, trackEvent(480, 0x90, 64, 100))
	track.events = append(track.events, endOfTrackEvent(480))
	mf := buildMidi(t, &track)

	seq := NewMidiFileSequencer(s)
	seq.Play(mf, false)

	// Process the first tick: program change, pedal and note-on.
	seq.processEvents()
	if s.voices.activeVoiceCount == 0 {
		t.Fatal("expected the file's first note to sound")
	}
	if s.channels[0].patchNumber != 40 || !s.channels[0].holdPedal {
		t.Fatal("expected the file's program change and pedal to apply")
	}

	// Advance past the GM reset tick; the reset must have run.
	var resetIndex int
	for i, msg := range mf.messages {
		if msg.getMessageType() == msg_GmReset {
			resetIndex = i
			break
		}
	}
	seq.currentTime = mf.times[resetIndex]
	seq.blockWrote = s.BlockSize
	seq.processEvents()

	if s.voices.activeVoiceCount != 0 {
		t.Fatalf("file GM reset must stop the old note, got %d active", s.voices.activeVoiceCount)
	}
	if s.channels[0].patchNumber != 0 || s.channels[0].holdPedal {
		t.Fatal("file GM reset must restore the default channel state")
	}

	// Advance to the note-on after the reset, which must run on the default state.
	seq.currentTime = mf.times[resetIndex+1]
	seq.blockWrote = s.BlockSize
	seq.processEvents()

	if s.voices.activeVoiceCount == 0 {
		t.Fatal("expected the note after the reset to sound")
	}
	if s.channels[0].patchNumber != 0 {
		t.Fatalf("post-reset note must use the default program, got %d", s.channels[0].patchNumber)
	}
}
