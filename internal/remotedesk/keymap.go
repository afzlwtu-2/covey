package remotedesk

// keyLeftShift is KEY_LEFTSHIFT in linux/input-event-codes.h.
const keyLeftShift = 42

// usKeys maps printable ASCII to evdev key codes on a US layout.
var usKeys = map[rune]struct {
	code  int32
	shift bool
}{
	49:  {2, false},  // '1'
	50:  {3, false},  // '2'
	51:  {4, false},  // '3'
	52:  {5, false},  // '4'
	53:  {6, false},  // '5'
	54:  {7, false},  // '6'
	55:  {8, false},  // '7'
	56:  {9, false},  // '8'
	57:  {10, false}, // '9'
	48:  {11, false}, // '0'
	45:  {12, false}, // '-'
	61:  {13, false}, // '='
	113: {16, false}, // 'q'
	81:  {16, true},
	119: {17, false}, // 'w'
	87:  {17, true},
	101: {18, false}, // 'e'
	69:  {18, true},
	114: {19, false}, // 'r'
	82:  {19, true},
	116: {20, false}, // 't'
	84:  {20, true},
	121: {21, false}, // 'y'
	89:  {21, true},
	117: {22, false}, // 'u'
	85:  {22, true},
	105: {23, false}, // 'i'
	73:  {23, true},
	111: {24, false}, // 'o'
	79:  {24, true},
	112: {25, false}, // 'p'
	80:  {25, true},
	91:  {26, false}, // '['
	93:  {27, false}, // ']'
	97:  {30, false}, // 'a'
	65:  {30, true},
	115: {31, false}, // 's'
	83:  {31, true},
	100: {32, false}, // 'd'
	68:  {32, true},
	102: {33, false}, // 'f'
	70:  {33, true},
	103: {34, false}, // 'g'
	71:  {34, true},
	104: {35, false}, // 'h'
	72:  {35, true},
	106: {36, false}, // 'j'
	74:  {36, true},
	107: {37, false}, // 'k'
	75:  {37, true},
	108: {38, false}, // 'l'
	76:  {38, true},
	59:  {39, false}, // ';'
	39:  {40, false}, // "'"
	96:  {41, false}, // '`'
	92:  {43, false}, // '\\'
	122: {44, false}, // 'z'
	90:  {44, true},
	120: {45, false}, // 'x'
	88:  {45, true},
	99:  {46, false}, // 'c'
	67:  {46, true},
	118: {47, false}, // 'v'
	86:  {47, true},
	98:  {48, false}, // 'b'
	66:  {48, true},
	110: {49, false}, // 'n'
	78:  {49, true},
	109: {50, false}, // 'm'
	77:  {50, true},
	44:  {51, false}, // ','
	46:  {52, false}, // '.'
	47:  {53, false}, // '/'
	32:  {57, false}, // ' '
	10:  {28, false}, // '\n'
	9:   {15, false}, // '\t'
	33:  {2, true},   // '!'
	64:  {3, true},   // '@'
	35:  {4, true},   // '#'
	36:  {5, true},   // '$'
	37:  {6, true},   // '%'
	94:  {7, true},   // '^'
	38:  {8, true},   // '&'
	42:  {9, true},   // '*'
	40:  {10, true},  // '('
	41:  {11, true},  // ')'
	95:  {12, true},  // '_'
	43:  {13, true},  // '+'
	123: {26, true},  // '{'
	125: {27, true},  // '}'
	58:  {39, true},  // ':'
	34:  {40, true},  // '"'
	126: {41, true},  // '~'
	124: {43, true},  // '|'
	60:  {51, true},  // '<'
	62:  {52, true},  // '>'
	63:  {53, true},  // '?'
}

// asciiKey returns the evdev key and whether Shift is needed for r.
func asciiKey(r rune) (int32, bool, bool) {
	k, ok := usKeys[r]
	return k.code, k.shift, ok
}
