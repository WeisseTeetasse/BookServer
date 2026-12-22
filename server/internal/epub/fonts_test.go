package epub_test

import (
	"bytes"
	"encoding/hex"
	"io"
	"testing"

	"bookserver/internal/epub/epubtest"
)

// xorStart scrambles (or unscrambles) the first n bytes with the key given
// in hex. The keys below were worked out apart from the code under test.
func xorStart(data []byte, keyHex string, n int) []byte {
	key, _ := hex.DecodeString(keyHex)
	out := bytes.Clone(data)
	for i := 0; i < n && i < len(out); i++ {
		out[i] ^= key[i%len(key)]
	}
	return out
}

func TestScrambledFonts(t *testing.T) {
	font := make([]byte, 3000)
	for i := range font {
		font[i] = byte(i*7 + i>>8)
	}
	const (
		// SHA-1 of "urn:uuid:6f1d2c3b-4a59-4e8d-9c0b-1a2b3c4d5e6f"
		idpfKey = "8392303ef054fb2daf29839071ff2666b87c31dc"
		// SHA-1 of "urn:isbn:9780316033664"
		isbnKey = "85d312c8fd4d30b2be620a5dae60c36d7cad075b"
		// the bytes of the UUID itself
		adobeKey = "6f1d2c3b4a594e8d9c0b1a2b3c4d5e6f"
	)
	const (
		idpf  = "http://www.idpf.org/2008/embedding"
		adobe = "http://ns.adobe.com/pdf/enc#RC"
	)
	encryption := func(entries ...[2]string) string {
		s := `<?xml version="1.0"?><encryption xmlns="urn:oasis:names:tc:opendocument:xmlns:container" xmlns:enc="http://www.w3.org/2001/04/xmlenc#">`
		for _, e := range entries {
			s += `<enc:EncryptedData><enc:EncryptionMethod Algorithm="` + e[0] + `"/><enc:CipherData><enc:CipherReference URI="` + e[1] + `"/></enc:CipherData></enc:EncryptedData>`
		}
		return s + `</encryption>`
	}
	// read gives a file as the server hands it out, and whether it came
	// still compressed.
	book := func(t *testing.T, opf, enc string, files map[string][]byte) func(string) ([]byte, bool) {
		entries := map[string]string{"META-INF/encryption.xml": enc}
		for n, d := range files {
			entries[n] = string(d)
		}
		b := openBytes(t, epubtest.Package(opf, entries))
		return func(name string) ([]byte, bool) {
			e, ok := b.Entry(name)
			if !ok {
				t.Fatalf("no entry %s", name)
			}
			rc, err := e.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer rc.Close()
			// Small reads: the key position must carry over between them.
			var out bytes.Buffer
			if _, err := io.CopyBuffer(&out, struct{ io.Reader }{rc}, make([]byte, 7)); err != nil {
				t.Fatal(err)
			}
			_, _, packed := e.Gzip()
			return out.Bytes(), packed
		}
	}

	t.Run("both methods", func(t *testing.T) {
		read := book(t, readerOPF("3.0", "", ""), encryption(
			[2]string{idpf, "OEBPS/fonts/one%20a.otf"},
			[2]string{adobe, "OEBPS/fonts/two.ttf"},
			[2]string{"http://www.w3.org/2001/04/xmlenc#aes128-cbc", "OEBPS/locked.otf"},
		), map[string][]byte{
			"OEBPS/fonts/one a.otf": xorStart(font, idpfKey, 1040),
			"OEBPS/fonts/two.ttf":   xorStart(font, adobeKey, 1024),
			"OEBPS/locked.otf":      xorStart(font, idpfKey, 100),
			"OEBPS/plain.otf":       font,
		})
		for _, name := range []string{"OEBPS/fonts/one a.otf", "OEBPS/fonts/two.ttf"} {
			got, packed := read(name)
			if !bytes.Equal(got, font) {
				t.Errorf("%s was not unscrambled", name)
			}
			if packed {
				t.Errorf("%s would be sent as it lies in the zip", name)
			}
		}
		// What cannot be undone is handed out as it is; other files too.
		if got, _ := read("OEBPS/locked.otf"); !bytes.Equal(got, xorStart(font, idpfKey, 100)) {
			t.Error("a file with an unknown method was changed")
		}
		if got, packed := read("OEBPS/plain.otf"); !bytes.Equal(got, font) || !packed {
			t.Error("a plain font was changed, or not handed over compressed")
		}
	})

	t.Run("white space in the identifier is not part of the key", func(t *testing.T) {
		opf := `<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="uid">
		 <metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:identifier>other</dc:identifier>
		  <dc:identifier id="uid">
		    urn:isbn: 978031 6033664
		  </dc:identifier></metadata><manifest/><spine/></package>`
		read := book(t, opf, encryption([2]string{idpf, "OEBPS/f.otf"}),
			map[string][]byte{"OEBPS/f.otf": xorStart(font, isbnKey, 1040)})
		if got, _ := read("OEBPS/f.otf"); !bytes.Equal(got, font) {
			t.Error("not unscrambled")
		}
	})

	t.Run("a font shorter than the scrambled part", func(t *testing.T) {
		short := font[:600]
		read := book(t, readerOPF("3.0", "", ""), encryption([2]string{adobe, "OEBPS/f.otf"}),
			map[string][]byte{"OEBPS/f.otf": xorStart(short, adobeKey, 1024)})
		if got, _ := read("OEBPS/f.otf"); !bytes.Equal(got, short) {
			t.Error("not unscrambled")
		}
	})
}
