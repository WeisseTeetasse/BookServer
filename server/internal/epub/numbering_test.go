package epub

import "testing"

func TestReadHeading(t *testing.T) {
	for text, want := range map[string]heading{
		"Chapter 3":                          {kindChapter, 3, formDigits},
		"CHAPTER TWENTY-ONE":                 {kindChapter, 21, formWord},
		"Chapter Twenty One":                 {kindChapter, 21, formWord},
		"Chapter One Hundred":                {kindChapter, 100, formWord},
		"Chapter One Hundred and Twenty-One": {kindChapter, 121, formWord},
		"ONE HUNDRED TWO":                    {kindNumber, 102, formWord},
		"Chapter XLIV":                       {kindChapter, 44, formRoman},
		"3. The Harbour":                     {kindChapter, 3, formDigits},
		"3: The Harbour":                     {kindChapter, 3, formDigits},
		"Kapitel 12":                         {kindChapter, 12, formDigits},
		"Einundzwanzigstes Kapitel":          {kindChapter, 21, formWord},
		"DREISSIGSTES KAPITEL":               {kindChapter, 30, formWord},
		"12":                                 {kindNumber, 12, formDigits},
		"[ 1 ]":                              {kindNumber, 1, formDigits},
		"IX":                                 {kindNumber, 9, formRoman},
		"Seventeen":                          {kindNumber, 17, formWord},
		"Zero":                               {kindNumber, 0, formWord},
		"PART II":                            {kindPart, 2, formRoman},
		"Part the First":                     {kindPart, 1, formWord},
		"Zweites Buch":                       {kindPart, 2, formWord},
		"Book Three: The Harbour":            {kindPart, 3, formWord},
		"Book 3 of the Harbour":              {}, // a series
		"Prologue":                           {kind: kindMatter},
		"Prologue: To the Harbour":           {kind: kindMatter},
		"Author’s Note":                      {kind: kindMatter},
		"Interlude":                          {kind: kindInside},
		"Table of Contents":                  {kind: kindSkip},
		"The Harbour":                        {},
		"Credits":                            {kind: kindMatter},
		"Credits and Debts":                  {},
		"Reading Group Guide":                {kind: kindMatter},
		"An Excerpt from The Next Boat":      {kind: kindMatter},
		"Notes from the Harbour":             {},
		"Partings":                           {},
		"Chapter 210":                        {kindChapter, 210, formDigits},
		"210. The Harbour":                   {kindChapter, 210, formDigits},
		"300: The Harbour":                   {},
		"Part 451":                           {},
		"210":                                {}, // a page
		"1984":                               {}, // a year
		"3 men in a boat":                    {},
		"I am Legend":                        {},
		"* * *":                              {},
		"":                                   {},
	} {
		if got := readHeading(text); got != want {
			t.Errorf("%q: %+v, want %+v", text, got, want)
		}
	}
}

func TestRoman(t *testing.T) {
	for s, want := range map[string]int{
		"i": 1, "iv": 4, "ix": 9, "xiv": 14, "xl": 40, "xcix": 99, "cxxi": 121,
		"": 0, "iiii": 0, "vx": 0, "mix": 0, "ic": 0,
	} {
		if got := roman(s); got != want {
			t.Errorf("%q: %d, want %d", s, got, want)
		}
	}
}

func TestCloseUp(t *testing.T) {
	for line, want := range map[string]string{
		"C H A P T E R   1 0":     "CHAPTER 10",
		"C H A P T E R 1 0":       "CHAPTER 10",
		"T H E   H A R B O U R":   "THE HARBOUR",
		"  The   Harbour ":        "The Harbour",
		"I am I and so it is":     "I am I and so it is",
		"A B C":                   "A B C", // too short to tell
		"Vitamin C and D for all": "Vitamin C and D for all",
	} {
		if got := closeUp(line); got != want {
			t.Errorf("%q: %q, want %q", line, got, want)
		}
	}
}
