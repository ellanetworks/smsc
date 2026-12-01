package tpdu

import "strings"

const amlHeader = `A"ML=`

// ETSI TS 103 625 clause 6.1.1
// ETSI TS 103 625 clause 6.2.2
func IsAML(b []byte) bool {
	s, err := DecodeSubmit(b)
	if err != nil {
		return false
	}

	header, payload, err := SplitUserData(s.UserDataHeader, s.UserData)
	if err != nil {
		return false
	}

	switch {
	case IsSeptetCoded(s.DataCodingScheme):
		return strings.HasPrefix(decodeGSM7(s.UserData, len(header), int(s.UserDataLength)), amlHeader)
	case IsUCS2(s.DataCodingScheme):
		return strings.HasPrefix(decodeUCS2(payload), amlHeader)
	default:
		return strings.HasPrefix(string(payload), amlHeader) || packedPrefix(payload, septetAt) ||
			packedPrefix(payload, septetAtBigEndian)
	}
}

func packedPrefix(payload []byte, at func([]byte, int) byte) bool {
	if len(payload)*8/7 < len(amlHeader) {
		return false
	}

	for i := range len(amlHeader) {
		if gsm7Basic[at(payload, i)] != rune(amlHeader[i]) {
			return false
		}
	}

	return true
}

// ETSI TS 103 625 clause 6.2.2
func septetAtBigEndian(b []byte, i int) byte {
	var s byte

	for k := range 7 {
		bit := i*7 + k
		if bit/8 >= len(b) {
			return s
		}

		s = s<<1 | b[bit/8]>>(7-bit%8)&1
	}

	return s
}
