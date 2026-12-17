package kinematics

import (
	"fmt"
	"math"
	"math/rand"
	"strings"
	"time"
	"unicode"
)

// CDPKeyEvent represents a low-level Input.dispatchKeyEvent payload.
type CDPKeyEvent struct {
	Type                  string        `json:"type"` // "rawKeyDown", "char", "keyUp"
	Key                   string        `json:"key,omitempty"`
	Code                  string        `json:"code,omitempty"`
	Text                  string        `json:"text,omitempty"`
	UnmodifiedText        string        `json:"unmodifiedText,omitempty"`
	WindowsVirtualKeyCode int           `json:"windowsVirtualKeyCode,omitempty"`
	NativeVirtualKeyCode  int           `json:"nativeVirtualKeyCode,omitempty"`
	Delay                 time.Duration `json:"delay"` // delay before this event or duration
}

// KeyDescriptor describes mapping from a rune to CDP key information.
type KeyDescriptor struct {
	Key                   string
	Code                  string
	WindowsVirtualKeyCode int
	Shift                 bool
}

// Adjacent typo map for common QWERTY layout.
var qwertyNeighbors = map[rune][]rune{
	'a': {'q', 'w', 's', 'z'},
	'b': {'v', 'g', 'h', 'n'},
	'c': {'x', 'd', 'f', 'v'},
	'd': {'e', 'r', 'f', 'c', 'x', 's'},
	'e': {'w', 'r', 'd', 's'},
	'f': {'r', 't', 'g', 'v', 'c', 'd'},
	'g': {'t', 'y', 'h', 'b', 'v', 'f'},
	'h': {'y', 'u', 'j', 'n', 'b', 'g'},
	'i': {'u', 'o', 'k', 'j'},
	'j': {'u', 'i', 'k', 'm', 'n', 'h'},
	'k': {'i', 'o', 'l', 'm', 'j'},
	'l': {'o', 'p', 'k'},
	'm': {'n', 'j', 'k'},
	'n': {'b', 'h', 'j', 'm'},
	'o': {'i', 'p', 'l', 'k'},
	'p': {'o', 'l'},
	'q': {'w', 'a'},
	'r': {'e', 't', 'f', 'd'},
	's': {'w', 'e', 'd', 'x', 'z', 'a'},
	't': {'r', 'y', 'g', 'f'},
	'u': {'y', 'i', 'j', 'h'},
	'v': {'c', 'f', 'g', 'b'},
	'w': {'q', 'e', 's', 'a'},
	'x': {'z', 's', 'd', 'c'},
	'y': {'t', 'u', 'h', 'g'},
	'z': {'a', 's', 'x'},
}

// GetKeyDescriptor returns key metadata for standard ASCII runes.
func GetKeyDescriptor(r rune) KeyDescriptor {
	if r >= 'a' && r <= 'z' {
		upper := unicode.ToUpper(r)
		return KeyDescriptor{
			Key:                   string(r),
			Code:                  fmt.Sprintf("Key%c", upper),
			WindowsVirtualKeyCode: int(upper),
			Shift:                 false,
		}
	}
	if r >= 'A' && r <= 'Z' {
		return KeyDescriptor{
			Key:                   string(r),
			Code:                  fmt.Sprintf("Key%c", r),
			WindowsVirtualKeyCode: int(r),
			Shift:                 true,
		}
	}
	if r >= '0' && r <= '9' {
		return KeyDescriptor{
			Key:                   string(r),
			Code:                  fmt.Sprintf("Digit%c", r),
			WindowsVirtualKeyCode: int(r),
			Shift:                 false,
		}
	}
	switch r {
	case ' ':
		return KeyDescriptor{Key: " ", Code: "Space", WindowsVirtualKeyCode: 32}
	case '\n':
		return KeyDescriptor{Key: "Enter", Code: "Enter", WindowsVirtualKeyCode: 13}
	case '\t':
		return KeyDescriptor{Key: "Tab", Code: "Tab", WindowsVirtualKeyCode: 9}
	case '\b':
		return KeyDescriptor{Key: "Backspace", Code: "Backspace", WindowsVirtualKeyCode: 8}
	case '-':
		return KeyDescriptor{Key: "-", Code: "Minus", WindowsVirtualKeyCode: 189}
	case '_':
		return KeyDescriptor{Key: "_", Code: "Minus", WindowsVirtualKeyCode: 189, Shift: true}
	case '=':
		return KeyDescriptor{Key: "=", Code: "Equal", WindowsVirtualKeyCode: 187}
	case '+':
		return KeyDescriptor{Key: "+", Code: "Equal", WindowsVirtualKeyCode: 187, Shift: true}
	case '.':
		return KeyDescriptor{Key: ".", Code: "Period", WindowsVirtualKeyCode: 190}
	case ',':
		return KeyDescriptor{Key: ",", Code: "Comma", WindowsVirtualKeyCode: 188}
	case '/':
		return KeyDescriptor{Key: "/", Code: "Slash", WindowsVirtualKeyCode: 191}
	case ':':
		return KeyDescriptor{Key: ":", Code: "Semicolon", WindowsVirtualKeyCode: 186, Shift: true}
	case ';':
		return KeyDescriptor{Key: ";", Code: "Semicolon", WindowsVirtualKeyCode: 186}
	default:
		// Unicode fallback (e.g. Chinese characters, emojis)
		return KeyDescriptor{
			Key:                   string(r),
			Code:                  "",
			WindowsVirtualKeyCode: 0,
		}
	}
}

// GenerateTypingSequence builds a human-like CDP key event sequence for a given text.
// It injects:
//  1. Biological keypress duration (mean 60ms, std 15ms)
//  2. Inter-key Gaussian delay (mean 90ms, std 25ms)
//  3. Cognitive pauses at punctuation, spaces, and paragraph breaks (200-500ms)
//  4. Natural typo injection (approx 1.2% rate) with immediate backspace and correction
func GenerateTypingSequence(text string, allowTypos bool) []CDPKeyEvent {
	var events []CDPKeyEvent
	runes := []rune(text)

	for i := 0; i < len(runes); i++ {
		r := runes[i]

		// 1. Check for realistic typo injection on letters
		if allowTypos && unicode.IsLetter(r) && len(qwertyNeighbors[unicode.ToLower(r)]) > 0 && rand.Float64() < 0.012 {
			neighbors := qwertyNeighbors[unicode.ToLower(r)]
			typoRune := neighbors[rand.Intn(len(neighbors))]
			if unicode.IsUpper(r) {
				typoRune = unicode.ToUpper(typoRune)
			}

			// Type wrong key
			events = append(events, buildSingleKeyEvents(typoRune)...)

			// Realization latency (150ms - 350ms before human realizes typo)
			reactionDelay := time.Duration(150+rand.Intn(200)) * time.Millisecond
			if len(events) > 0 {
				events[len(events)-1].Delay += reactionDelay
			}

			// Backspace key
			events = append(events, buildSingleKeyEvents('\b')...)

			// Small pause after correction (50ms - 120ms)
			correctionPause := time.Duration(50+rand.Intn(70)) * time.Millisecond
			if len(events) > 0 {
				events[len(events)-1].Delay += correctionPause
			}
		}

		// 2. Type actual intended key
		keyEvts := buildSingleKeyEvents(r)

		// 3. Cognitive pause injection
		interKeyDelay := calculateInterKeyDelay(r, i, runes)
		if len(keyEvts) > 0 {
			keyEvts[0].Delay = interKeyDelay
		}

		events = append(events, keyEvts...)
	}

	return events
}

func buildSingleKeyEvents(r rune) []CDPKeyEvent {
	desc := GetKeyDescriptor(r)
	pressDuration := time.Duration(math.Max(35.0, 60.0+rand.NormFloat64()*15.0)) * time.Millisecond

	str := string(r)
	if r == '\b' {
		str = ""
	}

	return []CDPKeyEvent{
		{
			Type:                  "rawKeyDown",
			Key:                   desc.Key,
			Code:                  desc.Code,
			Text:                  str,
			UnmodifiedText:        str,
			WindowsVirtualKeyCode: desc.WindowsVirtualKeyCode,
			NativeVirtualKeyCode:  desc.WindowsVirtualKeyCode,
			Delay:                 10 * time.Millisecond,
		},
		{
			Type:                  "char",
			Key:                   desc.Key,
			Code:                  desc.Code,
			Text:                  str,
			UnmodifiedText:        str,
			WindowsVirtualKeyCode: desc.WindowsVirtualKeyCode,
			NativeVirtualKeyCode:  desc.WindowsVirtualKeyCode,
			Delay:                 0,
		},
		{
			Type:                  "keyUp",
			Key:                   desc.Key,
			Code:                  desc.Code,
			WindowsVirtualKeyCode: desc.WindowsVirtualKeyCode,
			NativeVirtualKeyCode:  desc.WindowsVirtualKeyCode,
			Delay:                 pressDuration,
		},
	}
}

func calculateInterKeyDelay(current rune, idx int, all []rune) time.Duration {
	baseDelay := math.Max(40.0, 95.0+rand.NormFloat64()*28.0)

	// Cognitive pause on punctuation or spaces
	if current == ' ' {
		baseDelay += 40.0 + rand.Float64()*60.0
	} else if strings.ContainsRune(",.?!;:，。？！", current) {
		baseDelay += 180.0 + rand.Float64()*220.0
	} else if current == '\n' {
		baseDelay += 300.0 + rand.Float64()*400.0
	}

	// First character of words often has a micro-hesitation
	if idx > 0 && all[idx-1] == ' ' {
		baseDelay += 30.0 + rand.Float64()*50.0
	}

	return time.Duration(baseDelay) * time.Millisecond
}