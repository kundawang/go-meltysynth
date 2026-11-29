package meltysynth

type channel struct {
	synthesizer         *Synthesizer
	isPercussionChannel bool

	bankNumber  int32
	patchNumber int32

	modulation int16
	volume     int16
	pan        int16
	expression int16
	holdPedal  bool

	reverbSend byte
	chorusSend byte

	rpn            int16
	pitchBendRange int16
	coarseTune     int16
	fineTune       int16

	pitchBend float32

	// Aftertouch (pressure) state. The values are kept in the MIDI range
	// 0..127. They only affect the output when the synthesizer enables the
	// aftertouch response.
	channelPressure int32
	keyPressure     [128]int32
}

func newChannel(s *Synthesizer, isPercussionChannel bool) *channel {
	result := new(channel)

	result.synthesizer = s
	result.isPercussionChannel = isPercussionChannel

	result.reset()

	return result
}

// resetPressure clears both pressure states without touching the other
// controllers. It is used when the aftertouch response is switched off at
// runtime, so that stale pressure cannot reappear when it is switched on.
func (ch *channel) resetPressure() {
	ch.channelPressure = 0
	for i := 0; i < len(ch.keyPressure); i++ {
		ch.keyPressure[i] = 0
	}
}

func (ch *channel) reset() {
	if ch.isPercussionChannel {
		ch.bankNumber = 128
	} else {
		ch.bankNumber = 0
	}

	ch.patchNumber = 0

	ch.modulation = 0
	ch.volume = 100 << 7
	ch.pan = 64 << 7
	ch.expression = 127 << 7
	ch.holdPedal = false

	ch.reverbSend = 40
	ch.chorusSend = 0

	ch.rpn = -1
	ch.pitchBendRange = 2 << 7
	ch.coarseTune = 0
	ch.fineTune = 8192

	ch.pitchBend = 0

	ch.resetPressure()
}

func (ch *channel) resetAllControllers() {
	ch.modulation = 0
	ch.expression = 127 << 7
	ch.holdPedal = false

	ch.rpn = -1

	ch.pitchBend = 0

	// According to the MIDI specification, resetting all controllers also
	// clears the channel and polyphonic key pressure.
	ch.resetPressure()
}

func (ch *channel) setBank(value int32) {
	ch.bankNumber = value

	if ch.isPercussionChannel {
		ch.bankNumber += 128
	}
}

func (ch *channel) setPatch(value int32) {
	ch.patchNumber = value
}

func (ch *channel) setModulationCoarse(value int32) {
	ch.modulation = int16((int32(ch.modulation) & 0x7F) | (value << 7))
}

func (ch *channel) setModulationFine(value int32) {
	ch.modulation = int16((int32(ch.modulation) & 0xFF80) | value)
}

func (ch *channel) setVolumeCoarse(value int32) {
	ch.volume = int16((int32(ch.volume) & 0x7F) | (value << 7))
}

func (ch *channel) setVolumeFine(value int32) {
	ch.volume = int16((int32(ch.volume) & 0xFF80) | value)
}

func (ch *channel) setPanCoarse(value int32) {
	ch.pan = int16((int32(ch.pan) & 0x7F) | (value << 7))
}

func (ch *channel) setPanFine(value int32) {
	ch.pan = int16((int32(ch.pan) & 0xFF80) | value)
}

func (ch *channel) setExpressionCoarse(value int32) {
	ch.expression = int16((int32(ch.expression) & 0x7F) | (value << 7))
}

func (ch *channel) setExpressionFine(value int32) {
	ch.expression = int16((int32(ch.expression) & 0xFF80) | value)
}

func (ch *channel) setHoldPedal(value int32) {
	ch.holdPedal = value >= 64
}

func (ch *channel) setReverbSend(value int32) {
	ch.reverbSend = byte(value)
}

func (ch *channel) setChorusSend(value int32) {
	ch.chorusSend = byte(value)
}

func (ch *channel) setRpnCoarse(value int32) {
	ch.rpn = int16((int32(ch.rpn) & 0x7F) | (value << 7))
}

func (ch *channel) setRpnFine(value int32) {
	ch.rpn = int16((int32(ch.rpn) & 0xFF80) | value)
}

func (ch *channel) dataEntryCoarse(value int32) {
	switch ch.rpn {
	case 0:
		ch.pitchBendRange = int16((int32(ch.pitchBendRange) & 0x7F) | (value << 7))
	case 1:
		ch.fineTune = int16((int32(ch.fineTune) & 0x7F) | (value << 7))
	case 2:
		ch.coarseTune = int16(value - 64)
	}
}

func (ch *channel) dataEntryFine(value int32) {
	switch ch.rpn {
	case 0:
		ch.pitchBendRange = int16((int32(ch.pitchBendRange) & 0xFF80) | value)
	case 1:
		ch.fineTune = int16((int32(ch.fineTune) & 0xFF80) | value)
	}
}

func (ch *channel) setPitchBend(value1 int32, value2 int32) {
	ch.pitchBend = (float32(1) / float32(8192)) * float32((value1|(value2<<7))-8192)
}

// setChannelPressure stores the channel pressure (MIDI message 0xD0).
// The value is clamped to 0..127.
func (ch *channel) setChannelPressure(value int32) {
	ch.channelPressure = clampPressure(value)
}

// setKeyPressure stores the pressure of a single key (MIDI message 0xA0).
// The value is clamped to 0..127. Keys outside the MIDI range are ignored.
// The per-key pressure is kept after note off, so that a key played again
// reuses it, and it is cleared by Reset All Controllers.
func (ch *channel) setKeyPressure(key int32, value int32) {
	if !(0 <= key && key < int32(len(ch.keyPressure))) {
		return
	}
	ch.keyPressure[key] = clampPressure(value)
}

func clampPressure(value int32) int32 {
	if value < 0 {
		return 0
	}
	if value > 127 {
		return 127
	}
	return value
}

// getAftertouchGain returns the gain factor applied to a voice of the given
// key. The per-key pressure and the channel pressure each contribute their own
// factor and are multiplied, so both stages of the test are independent:
// polyphonic pressure only changes its own key, and channel pressure moves
// every key of the channel by the same factor. Pressure 0 maps to 1 (no
// change) and pressure 127 to the full sensitivity. The result is always in
// [1, aftertouch_MaxGain].
func (ch *channel) getAftertouchGain(key int32) float32 {
	sensitivity := ch.synthesizer.getAftertouchSensitivity()

	var keyPressure int32
	if 0 <= key && key < int32(len(ch.keyPressure)) {
		keyPressure = ch.keyPressure[key]
	}

	gain := calcDecibelsToLinear(sensitivity*float32(keyPressure)/127) *
		calcDecibelsToLinear(sensitivity*float32(ch.channelPressure)/127)

	return calcClamp(gain, 1, aftertouch_MaxGain)
}

func (ch *channel) getModulation() float32 {
	return (float32(50) / float32(16383)) * float32(ch.modulation)
}

func (ch *channel) getVolume() float32 {
	return (float32(1) / float32(16383)) * float32(ch.volume)
}

func (ch *channel) getPan() float32 {
	return (float32(100)/float32(16383))*float32(ch.pan) - 50
}

func (ch *channel) getExpression() float32 {
	return (float32(1) / float32(16383)) * float32(ch.expression)
}

func (ch *channel) getReverbSend() float32 {
	return (float32(1) / float32(127)) * float32(ch.reverbSend)
}

func (ch *channel) getChorusSend() float32 {
	return (float32(1) / float32(127)) * float32(ch.chorusSend)
}

func (ch *channel) getPitchBendRange() float32 {
	return float32(ch.pitchBendRange>>7) + 0.01*float32(ch.pitchBendRange&0x7F)
}

func (ch *channel) getTune() float32 {
	return float32(ch.coarseTune) + (float32(1)/float32(8192))*float32(ch.fineTune-8192)
}

func (ch *channel) getPitchBend() float32 {
	return ch.getPitchBendRange() * ch.pitchBend
}
