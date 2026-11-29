package meltysynth

import (
	"math"
)

const (
	synth_channelCount      int32 = 16
	synth_percussionChannel int32 = 9
)

type Synthesizer struct {
	SoundFont             *SoundFont
	SampleRate            int32
	BlockSize             int32
	MaximumPolyphony      int32
	EnableReverbAndChorus bool

	minimumVoiceDuration int32

	presetLookup  map[int32]*Preset
	defaultPreset *Preset

	channels []*channel

	voices *voiceCollection

	blockLeft  []float32
	blockRight []float32

	inverseBlockSize float32

	// blockRead counts how many samples of the current block have already
	// been handed out. A value of BlockSize means the next block has to be
	// synthesized before more samples can be read.
	blockRead int32

	// noteBlockOffset is the offset inside the block currently being rendered
	// at which notes started by the next ProcessMidiMessage call should sound.
	// The MIDI sequencer sets it before dispatching block events.
	noteBlockOffset int32

	MasterVolume float32
}

func NewSynthesizer(sf *SoundFont, settings *SynthesizerSettings) (*Synthesizer, error) {
	err := settings.validate()
	if err != nil {
		return nil, err
	}

	result := new(Synthesizer)

	result.SoundFont = sf
	result.SampleRate = settings.SampleRate
	result.BlockSize = settings.BlockSize
	result.MaximumPolyphony = settings.MaximumPolyphony
	result.EnableReverbAndChorus = settings.EnableReverbAndChorus

	result.minimumVoiceDuration = settings.SampleRate / 500

	result.presetLookup = make(map[int32]*Preset)

	minPresetId := int32(math.MaxInt32)
	for i := 0; i < len(sf.Presets); i++ {
		preset := sf.Presets[i]
		// The preset ID is Int32, where the upper 16 bits represent the bank number
		// and the lower 16 bits represent the patch number.
		// This ID is used to search for presets by the combination of bank number
		// and patch number.
		presetId := (preset.BankNumber << 16) | preset.PatchNumber
		result.presetLookup[presetId] = preset

		// The preset with the minimum ID number will be default.
		// If the SoundFont is GM compatible, the piano will be chosen.
		if presetId < minPresetId {
			result.defaultPreset = preset
			minPresetId = presetId
		}
	}

	result.channels = make([]*channel, synth_channelCount)
	for i := int32(0); int(i) < len(result.channels); i++ {
		result.channels[i] = newChannel(result, i == synth_percussionChannel)
	}

	result.voices = newVoiceCollection(result, result.MaximumPolyphony)

	result.blockLeft = make([]float32, result.BlockSize)
	result.blockRight = make([]float32, result.BlockSize)

	result.inverseBlockSize = 1 / float32(result.BlockSize)

	result.blockRead = result.BlockSize

	result.MasterVolume = 0.5

	return result, nil
}

func (s *Synthesizer) ProcessMidiMessage(channel int32, command int32, data1 int32, data2 int32) {
	if !(0 <= channel && int(channel) < len(s.channels)) {
		return
	}

	channelInfo := s.channels[channel]

	switch command {
	case 0x80: // Note Off
		s.NoteOff(channel, data1)

	case 0x90: // Note On
		s.NoteOn(channel, data1, data2)

	case 0xB0: // Controller
		switch data1 {
		case 0x00: // Bank Selection
			channelInfo.setBank(data2)

		case 0x01: // Modulation Coarse
			channelInfo.setModulationCoarse(data2)

		case 0x21: // Modulation Fine
			channelInfo.setModulationFine(data2)

		case 0x06: // Data Entry Coarse
			channelInfo.dataEntryCoarse(data2)

		case 0x26: // Data Entry Fine
			channelInfo.dataEntryFine(data2)

		case 0x07: // Channel Volume Coarse
			channelInfo.setVolumeCoarse(data2)

		case 0x27: // Channel Volume Fine
			channelInfo.setVolumeFine(data2)

		case 0x0A: // Pan Coarse
			channelInfo.setPanCoarse(data2)

		case 0x2A: // Pan Fine
			channelInfo.setPanFine(data2)

		case 0x0B: // Expression Coarse
			channelInfo.setExpressionCoarse(data2)

		case 0x2B: // Expression Fine
			channelInfo.setExpressionFine(data2)

		case 0x40: // Hold Pedal
			channelInfo.setHoldPedal(data2)

		case 0x5B: // Reverb Send
			channelInfo.setReverbSend(data2)

		case 0x5D: // Chorus Send
			channelInfo.setChorusSend(data2)

		case 0x65: // RPN Coarse
			channelInfo.setRpnCoarse(data2)

		case 0x64: // RPN Fine
			channelInfo.setRpnFine(data2)

		case 0x78: // All Sound Off
			s.NoteOffAllChannel(channel, true)

		case 0x79: // Reset All Controllers
			s.ResetAllControllersChannel(channel)

		case 0x7B: // All Note Off
			s.NoteOffAllChannel(channel, false)
		}

	case 0xC0: // Program Change
		channelInfo.setPatch(data1)

	case 0xE0: // Pitch Bend
		channelInfo.setPitchBend(data1, data2)
	}
}

func (s *Synthesizer) NoteOff(channel int32, key int32) {
	if !(0 <= channel && int(channel) < len(s.channels)) {
		return
	}

	for i := int32(0); i < s.voices.activeVoiceCount; i++ {
		voice := s.voices.voices[i]
		if voice.channel == channel && voice.key == key {
			voice.end()
		}
	}
}

func (s *Synthesizer) NoteOn(channel int32, key int32, velocity int32) {
	if velocity == 0 {
		s.NoteOff(channel, key)
		return
	}

	if !(0 <= channel && int(channel) < len(s.channels)) {
		return
	}

	channelInfo := s.channels[channel]
	presetId := (channelInfo.bankNumber << 16) | channelInfo.patchNumber

	preset, found := s.presetLookup[presetId]
	if !found {
		// Try fallback to the GM sound set.
		// Normally, the given patch number + the bank number 0 will work.
		// For drums (bank number >= 128), it seems to be better to select the standard set (128:0).
		var gmPresetId int32
		if channelInfo.bankNumber < 128 {
			gmPresetId = channelInfo.patchNumber
		} else {
			gmPresetId = 128 << 16
		}

		preset, found = s.presetLookup[gmPresetId]
		if !found {
			// No corresponding preset was found. Use the default one...
			preset = s.defaultPreset
		}
	}

	presetCount := len(preset.Regions)
	for i := 0; i < presetCount; i++ {
		presetRegion := preset.Regions[i]
		if presetRegion.contains(key, velocity) {
			instrumentCount := len(presetRegion.Instrument.Regions)
			for j := 0; j < instrumentCount; j++ {
				instrumentRegion := presetRegion.Instrument.Regions[j]
				if instrumentRegion.contains(key, velocity) {
					regionPair := newRegionPair(presetRegion, instrumentRegion)

					voice := s.voices.requestNew(instrumentRegion, channel)
					if voice != nil {
						voice.startAt(regionPair, channel, key, velocity, s.noteBlockOffset)
					}
				}
			}
		}
	}
}

func (s *Synthesizer) NoteOffAll(immediate bool) {
	if immediate {
		s.voices.clear()
	} else {
		for i := 0; i < int(s.voices.activeVoiceCount); i++ {
			s.voices.voices[i].end()
		}
	}
}

func (s *Synthesizer) NoteOffAllChannel(channel int32, immediate bool) {
	if immediate {
		for i := 0; i < int(s.voices.activeVoiceCount); i++ {
			if s.voices.voices[i].channel == channel {
				s.voices.voices[i].kill()
			}
		}
		return
	}
	for i := 0; i < int(s.voices.activeVoiceCount); i++ {
		if s.voices.voices[i].channel == channel {
			s.voices.voices[i].end()
		}
	}
}

func (s *Synthesizer) ResetAllControllers() {
	channelCount := len(s.channels)
	for i := 0; i < channelCount; i++ {
		s.channels[i].resetAllControllers()
	}
}

func (s *Synthesizer) ResetAllControllersChannel(channel int32) {
	if !(0 <= channel && int(channel) < len(s.channels)) {
		return
	}

	s.channels[channel].resetAllControllers()
}

// forceReleaseStraddling releases, at the next block and ignoring the hold
// pedal, only the voices that are still sounding after all events up to the end
// of a segment have been applied. The sequencer uses it at a loop boundary so a
// note held across the boundary does not bleed into the repeated region, while
// notes released by a note-off exactly at the boundary are left untouched.
func (s *Synthesizer) forceReleaseStraddling() {
	for i := int32(0); i < s.voices.activeVoiceCount; i++ {
		if s.voices.voices[i].voiceState == voice_Playing {
			s.voices.voices[i].forceRelease()
		}
	}
}

func (s *Synthesizer) Reset() {
	s.voices.clear()

	channelCount := len(s.channels)
	for i := 0; i < channelCount; i++ {
		s.channels[i].reset()
	}

	s.blockRead = s.BlockSize
	s.noteBlockOffset = 0
}

func (s *Synthesizer) Render(left []float32, right []float32) {
	var wrote int32
	length := int32(len(left))
	for wrote < length {
		if s.blockRead == s.BlockSize {
			s.renderBlock()
			s.blockRead = 0
		}

		srcRem := s.BlockSize - s.blockRead
		dstRem := int32(length - wrote)
		rem := int32(math.Min(float64(srcRem), float64(dstRem)))

		for i := int32(0); i < rem; i++ {
			left[wrote+i] = s.blockLeft[s.blockRead+i]
			right[wrote+i] = s.blockRight[s.blockRead+i]
		}

		s.blockRead += rem
		wrote += rem
	}
}

// invalidateBlock discards the cached block so that the next render starts a
// fresh block. It is called when the sequencer wraps around a loop, where the
// block grid has to be re-aligned to the new position.
func (s *Synthesizer) invalidateBlock() {
	s.blockRead = s.BlockSize
	s.noteBlockOffset = 0
}

// setNoteBlockOffset records the offset inside the block currently being
// rendered at which subsequently dispatched note-on events should start.
func (s *Synthesizer) setNoteBlockOffset(offset int32) {
	s.noteBlockOffset = offset
}

// renderBlockAt synthesizes one full block after the caller has dispatched
// every MIDI event belonging to it. Any note-on events dispatched for this
// block already recorded their internal offset via setNoteBlockOffset.
func (s *Synthesizer) renderBlockAt() {
	s.renderBlock()
	s.blockRead = 0
	s.noteBlockOffset = 0
}

// readBlockRange copies length samples starting at offset out of the cached,
// already rendered block. It does not advance any synthesis state, so a block
// can be split across arbitrarily many reads without changing the output.
func (s *Synthesizer) readBlockRange(offset int32, length int32, left []float32, right []float32) {
	for i := int32(0); i < length; i++ {
		left[i] = s.blockLeft[offset+i]
		right[i] = s.blockRight[offset+i]
	}
	s.blockRead = offset + length
}

func (s *Synthesizer) renderBlock() {
	s.voices.process()

	for i := 0; i < int(s.BlockSize); i++ {
		s.blockLeft[i] = 0
		s.blockRight[i] = 0
	}

	for i := 0; i < int(s.voices.activeVoiceCount); i++ {
		voice := s.voices.voices[i]
		previousGainLeft := s.MasterVolume * voice.previousMixGainLeft
		currentGainLeft := s.MasterVolume * voice.currentMixGainLeft
		s.writeBlock(previousGainLeft, currentGainLeft, voice.block, s.blockLeft)
		var previousGainRight = s.MasterVolume * voice.previousMixGainRight
		var currentGainRight = s.MasterVolume * voice.currentMixGainRight
		s.writeBlock(previousGainRight, currentGainRight, voice.block, s.blockRight)
	}
}

func (s *Synthesizer) writeBlock(previousGain float32, currentGain float32, source []float32, destination []float32) {
	if math.Max(float64(previousGain), float64(currentGain)) < float64(nonAudible) {
		return
	}

	if math.Abs(float64(currentGain-previousGain)) < 1.0e-3 {
		arrayMultiplyAdd(currentGain, source, destination)
	} else {
		step := s.inverseBlockSize * (currentGain - previousGain)
		arrayMultiplyAddSlope(previousGain, step, source, destination)
	}
}
