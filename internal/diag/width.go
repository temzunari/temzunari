package diag

import "unicode"

const (
	widthZero           = 0
	widthNarrow         = 1
	widthWide           = 2
	binarySearchDivisor = 2
)

type runeRange struct {
	lo rune
	hi rune
}

// getEastAsianWideRanges returns Unicode Standard Annex #11 (East Asian Width)
// Wide (W) and Fullwidth (F) code-point ranges for terminal column alignment.
func getEastAsianWideRanges() [65]runeRange {
	return [65]runeRange{
	{0x1100, 0x115F},   // Hangul Jamo init. consonants
	{0x231A, 0x231B},   // Watch, Hourglass
	{0x2329, 0x232A},   // Angle brackets
	{0x23E9, 0x23EC},   // Media arrows
	{0x23F0, 0x23F0},   // Alarm clock
	{0x23F3, 0x23F3},   // Hourglass with flowing sand
	{0x25FD, 0x25FE},   // Medium small squares
	{0x2614, 0x2615},   // Umbrella, hot beverage
	{0x2648, 0x2653},   // Zodiac
	{0x267F, 0x267F},   // Wheelchair
	{0x2693, 0x2693},   // Anchor
	{0x26A1, 0x26A1},   // High voltage
	{0x26AA, 0x26AB},   // Circles
	{0x26BD, 0x26BE},   // Soccer, baseball
	{0x26C4, 0x26C5},   // Snowman, sun behind cloud
	{0x26CE, 0x26CE},   // Ophiuchus
	{0x26D4, 0x26D4},   // No entry
	{0x26EA, 0x26EA},   // Church
	{0x26F2, 0x26F3},   // Fountain, flag in hole
	{0x26F5, 0x26F5},   // Sailboat
	{0x26FA, 0x26FA},   // Tent
	{0x26FD, 0x26FD},   // Fuel pump
	{0x2705, 0x2705},   // Check mark
	{0x270A, 0x270B},   // Fist, raised hand
	{0x2728, 0x2728},   // Sparkles
	{0x274C, 0x274C},   // Cross mark
	{0x274E, 0x274E},   // Cross mark button
	{0x2753, 0x2755},   // Question/exclamation
	{0x2757, 0x2757},   // Heavy exclamation
	{0x2795, 0x2797},   // Plus/minus/divide
	{0x27B0, 0x27B0},   // Curly loop
	{0x27BF, 0x27BF},   // Double curly loop
	{0x2B1B, 0x2B1C},   // Large squares
	{0x2B50, 0x2B50},   // Star
	{0x2B55, 0x2B55},   // Heavy large circle
	{0x2E80, 0x303E},   // CJK Radicals .. CJK Symbols and Punctuation
	{0x3041, 0x33FF},   // Hiragana, Katakana, Bopomofo, Hangul Compat, Kanbun, CJK Compat
	{0x3400, 0x4DBF},   // CJK Unified Ideographs Extension A
	{0x4E00, 0x9FFF},   // CJK Unified Ideographs
	{0xA000, 0xA4CF},   // Yi Syllables & Radicals
	{0xA960, 0xA97F},   // Hangul Jamo Extended-A
	{0xAC00, 0xD7A3},   // Hangul Syllables
	{0xF900, 0xFAFF},   // CJK Compatibility Ideographs
	{0xFE10, 0xFE19},   // Vertical Forms
	{0xFE30, 0xFE6F},   // CJK Compatibility Forms & Small Form Variants
	{0xFF01, 0xFF60},   // Fullwidth ASCII & Punctuation
	{0xFFE0, 0xFFE6},   // Fullwidth Currency & Symbols
	{0x16FE0, 0x16FFF}, // Ideographic Symbols and Punctuation
	{0x17000, 0x187FF}, // Tangut
	{0x18800, 0x18AFF}, // Tangut Components
	{0x18B00, 0x18CFF}, // Khitan Small Script
	{0x18D00, 0x18D7F}, // Tangut Supplement
	{0x1AFF0, 0x1B2FF}, // Kana Extended / Supplement / Nushu
	{0x1F004, 0x1F004}, // Mahjong
	{0x1F0CF, 0x1F0CF}, // Playing card black joker
	{0x1F18E, 0x1F18E}, // Negative squared AB
	{0x1F191, 0x1F19A}, // Squared symbols
	{0x1F200, 0x1F2FF}, // Enclosed Ideographic Supplement
	{0x1F300, 0x1F64F}, // Misc Symbols & Pictographs, Emoticons
	{0x1F680, 0x1F6FF}, // Transport & Map Symbols
	{0x1F7E0, 0x1F7EB}, // Geometric Shapes Extended colored circles/squares
	{0x1F900, 0x1FAFF}, // Supplemental Symbols and Pictographs, Symbols Extended-A
	{0x20000, 0x2FFFD}, // CJK Unified Ideographs Extensions B..F
	{0x30000, 0x3FFFD}, // CJK Unified Ideographs Extensions G+
	}
}

// RuneDisplayWidth returns the terminal column width of char (0 for combining/format/control
// runes, 2 for UAX #11 East Asian Wide/Fullwidth runes, and 1 otherwise).
func RuneDisplayWidth(char rune) int {
	if char == 0 || char < 0x20 || (char >= 0x7F && char < 0xA0) {
		return widthZero
	}

	if unicode.Is(unicode.Mn, char) || unicode.Is(unicode.Me, char) || unicode.Is(unicode.Cf, char) {
		return widthZero
	}

	if isEastAsianWide(char) {
		return widthWide
	}

	return widthNarrow
}

// StringDisplayWidth returns the total terminal column width of text, expanding tabs to tabWidth.
func StringDisplayWidth(text string, tabWidth int) int {
	if tabWidth <= 0 {
		tabWidth = defaultTabWidth
	}

	total := 0

	for _, char := range text {
		if char == '\t' {
			total += tabWidth

			continue
		}

		total += RuneDisplayWidth(char)
	}

	return total
}

func isEastAsianWide(char rune) bool {
	ranges := getEastAsianWideRanges()
	if char < ranges[0].lo {
		return false
	}

	low := 0
	high := len(ranges)

	for low < high {
		mid := low + (high-low)/binarySearchDivisor
		entry := ranges[mid]

		switch {
		case char < entry.lo:
			high = mid
		case char > entry.hi:
			low = mid + 1
		default:
			return true
		}
	}

	return false
}
