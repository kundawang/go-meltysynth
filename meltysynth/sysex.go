package meltysynth

// gmSystemOn is the standard General MIDI System On message
// (Universal Non-Realtime SysEx, broadcast device ID, sub-ID#1 = 0x09,
// sub-ID#2 = 0x01), including the leading 0xF0 and trailing 0xF7.
var gmSystemOn = [...]byte{0xF0, 0x7E, 0x7F, 0x09, 0x01, 0xF7}

// isGmSystemOn reports whether data is the complete standard
// GM System On SysEx message. Manufacturer-specific SysEx
// (for example GS or XG reset), messages with another device ID,
// truncated payloads and extra bytes never match.
func isGmSystemOn(data []byte) bool {
	if len(data) != len(gmSystemOn) {
		return false
	}
	for i := 0; i < len(gmSystemOn); i++ {
		if data[i] != gmSystemOn[i] {
			return false
		}
	}
	return true
}

// ProcessSysEx handles a complete MIDI system exclusive message.
// The message must be a full SysEx packet including the leading 0xF0
// and the trailing 0xF7; partial packets and other SysEx messages
// are ignored. The only recognized message is the standard GM System
// On message, which resets every channel (program and bank, controllers,
// pedals and tuning) and stops all sounding voices. File playback and
// live input go through the same code path.
func (s *Synthesizer) ProcessSysEx(data []byte) {
	if isGmSystemOn(data) {
		s.Reset()
	}
}
