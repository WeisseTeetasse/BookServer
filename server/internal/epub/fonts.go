package epub

import (
	"crypto/sha1"
	"encoding/hex"
	"io"
	"strings"
)

// Scrambled fonts. Publishers may XOR the start of an embedded font with a
// key made from the book's identifier; META-INF/encryption.xml says which
// files and how. A browser cannot undo that, so the server does.
//
//   - IDPF (EPUB specification): key = SHA-1 of the unique identifier
//     without white space; the first 1040 bytes.
//   - Adobe: key = the 16 bytes of the book's UUID; the first 1024 bytes.
//
// Anything else listed there (DRM) cannot be undone and is left alone.

const (
	idpfAlgorithm  = "http://www.idpf.org/2008/embedding"
	adobeAlgorithm = "http://ns.adobe.com/pdf/enc#RC"
)

type scramble struct {
	key []byte
	n   int // how many bytes from the start
}

func (b *Book) readEncryption() {
	if b.files["META-INF/encryption.xml"] == nil {
		return
	}
	data, err := b.read("META-INF/encryption.xml", maxXMLSize)
	if err != nil {
		return
	}
	root, err := parseXML(data)
	if err != nil {
		return
	}
	for _, ed := range root.findAll("encrypteddata") {
		method := ed.child("encryptionmethod")
		refs := ed.findAll("cipherreference")
		if method == nil || len(refs) == 0 {
			continue
		}
		var s scramble
		switch method.attr("algorithm") {
		case idpfAlgorithm:
			s = idpfScramble(b.uniqueID)
		case adobeAlgorithm:
			s = adobeScramble(append([]string{b.uniqueID}, b.identifiers...))
		}
		if s.key == nil {
			continue
		}
		for _, ref := range refs {
			// Paths here count from the top of the zip, not from META-INF.
			p := b.resolve("", ref.attr("uri"))
			if b.scrambled == nil {
				b.scrambled = map[string]scramble{}
			}
			b.scrambled[p] = s
		}
	}
}

func idpfScramble(id string) scramble {
	id = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n':
			return -1
		}
		return r
	}, id)
	if id == "" {
		return scramble{}
	}
	sum := sha1.Sum([]byte(id))
	return scramble{key: sum[:], n: 1040}
}

// adobeScramble takes the first of the identifiers that is a UUID.
func adobeScramble(ids []string) scramble {
	for _, id := range ids {
		id = strings.ToLower(strings.TrimSpace(id))
		id = strings.TrimPrefix(id, "urn:uuid:")
		key, err := hex.DecodeString(strings.ReplaceAll(id, "-", ""))
		if err == nil && len(key) == 16 {
			return scramble{key: key, n: 1024}
		}
	}
	return scramble{}
}

// unscrambler undoes (or does: XOR works both ways) a scramble while
// reading.
type unscrambler struct {
	r   io.Reader
	s   scramble
	pos int
}

func (u *unscrambler) Read(p []byte) (int, error) {
	n, err := u.r.Read(p)
	for i := 0; i < n && u.pos < u.s.n; i++ {
		p[i] ^= u.s.key[u.pos%len(u.s.key)]
		u.pos++
	}
	return n, err
}
