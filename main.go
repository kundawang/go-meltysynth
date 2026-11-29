package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"time"

	"github.com/sinshu/go-meltysynth/meltysynth"
)

func main() {
	err := run()
	if err != nil {
		log.Fatal(err)
	}
}

func run() error {
	sf2Path := flag.String("sf2", "", "Sound font file location")
	outPath := flag.String("o", "out.pcm", "file to write pcm file to")
	midiPath := flag.String("midi", "", `midi file to synth, or "chord" for example`)
	loopStart := flag.String("loop-start", "", "marker text that starts the loop region (optional)")
	loopEnd := flag.String("loop-end", "", "marker text that ends the loop region (optional)")
	loopCount := flag.Int("loop-count", 0, "number of times to play the loop region; 0 loops forever")
	exit := flag.Bool("exit", false, "after a finite loop, play the outro once")
	flag.Parse()

	if len(*sf2Path) == 0 {
		flag.PrintDefaults()
		return fmt.Errorf("missing sf2 path")
	}
	if len(*outPath) == 0 {
		flag.PrintDefaults()
		return fmt.Errorf("missing output path")
	}
	if len(*midiPath) == 0 {
		flag.PrintDefaults()
		return fmt.Errorf("missing midi path")
	}

	sf2, err := os.Open(*sf2Path)
	if err != nil {
		return err
	}
	soundFont, err := meltysynth.NewSoundFont(sf2)
	sf2.Close()
	if err != nil {
		return err
	}

	switch *midiPath {
	default:
		err = midi(soundFont, *midiPath, *outPath, *loopStart, *loopEnd, *loopCount, *exit)
	case "chord":
		err = simpleChord(soundFont, *outPath)
	}
	if err != nil {
		return err
	}
	return nil
}

func simpleChord(soundFont *meltysynth.SoundFont, outputFile string) error {
	// Create the synthesizer.
	settings := meltysynth.NewSynthesizerSettings(44100)
	synthesizer, err := meltysynth.NewSynthesizer(soundFont, settings)
	if err != nil {
		return err
	}

	// Play some notes (middle C, E, G).
	synthesizer.NoteOn(0, 60, 100)
	synthesizer.NoteOn(0, 64, 100)
	synthesizer.NoteOn(0, 67, 100)

	// The output buffer (3 seconds).
	length := 3 * settings.SampleRate
	left := make([]float32, length)
	right := make([]float32, length)

	// Render the waveform.
	synthesizer.Render(left, right)

	return writeFile(left, right, outputFile)
}

func midi(soundFont *meltysynth.SoundFont, midiFilePath string, outputFile string, loopStart string, loopEnd string, loopCount int, exit bool) error {
	// Create the synthesizer.
	settings := meltysynth.NewSynthesizerSettings(44100)
	synthesizer, err := meltysynth.NewSynthesizer(soundFont, settings)
	if err != nil {
		return err
	}

	// Load the MIDI file.
	mid, err := os.Open(midiFilePath)
	if err != nil {
		return err
	}
	midiFile, err := meltysynth.NewMidiFile(mid)
	mid.Close()
	if err != nil {
		return err
	}

	// Create the MIDI sequencer.
	sequencer := meltysynth.NewMidiFileSequencer(synthesizer)

	// Choose between the historical whole-song loop, a marker-delimited loop
	// region and a plain one-shot playback.
	var renderLength time.Duration
	if loopStart != "" || loopEnd != "" {
		if loopStart == "" || loopEnd == "" {
			return fmt.Errorf("both -loop-start and -loop-end are required")
		}

		loopRange, ok, err := midiFile.GetLoopRange(loopStart, loopEnd)
		if err != nil || !ok {
			return fmt.Errorf("cannot resolve the loop markers %q..%q: %v", loopStart, loopEnd, err)
		}

		sequencer.PlayLoopRangeWithExit(midiFile, loopRange, loopCount, exit)

		// The first pass plays the intro and one run of the region; each extra
		// pass adds one region length. A finite loop with -exit also plays the
		// outro once. An infinite loop is previewed as two passes.
		passes := loopCount
		if passes <= 0 {
			passes = 2
		}
		renderLength = midiFile.GetLength()
		if loopCount > 0 {
			renderLength += time.Duration(passes-1) * (loopRange.End - loopRange.Start)
		} else {
			// Infinite: show one extra region so the repetition is audible.
			renderLength += loopRange.End - loopRange.Start
		}
	} else {
		sequencer.Play(midiFile, true)
		renderLength = midiFile.GetLength()
	}

	// The output buffer.
	length := int(float64(settings.SampleRate) * float64(renderLength) / float64(time.Second))
	left := make([]float32, length)
	right := make([]float32, length)

	// Render the waveform.
	sequencer.Render(left, right)

	return writeFile(left, right, outputFile)
}

func writeFile(left []float32, right []float32, filename string) error {
	f, err := os.Create(filename)
	if err != nil {
		return err
	}
	defer f.Close()

	return writePCMInterleavedInt16(left, right, f)
}

func writePCMInterleavedInt16(left []float32, right []float32, pcm io.Writer) error {
	length := len(left)
	var max float64

	for i := 0; i < length; i++ {
		absLeft := math.Abs(float64(left[i]))
		absRight := math.Abs(float64(right[i]))
		if max < absLeft {
			max = absLeft
		}
		if max < absRight {
			max = absRight
		}
	}

	a := 32768 * float32(0.99/max)

	data := make([]int16, 2*length)

	for i := 0; i < length; i++ {
		data[2*i] = int16(a * left[i])
		data[2*i+1] = int16(a * right[i])
	}

	return binary.Write(pcm, binary.LittleEndian, data)
}
