package remote

import (
	"slices"
	"testing"
)

func TestSpokenTextFull(t *testing.T) {
	cases := []struct{ name, md, want string }{
		{"table skipped", "Je t'ai préparé le tableau.\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\nOn a atteint 1000 t/s.", "Je t'ai préparé le tableau.\nOn a atteint 1000 t/s."},
		{"details skipped", "Intro.\n<!-- details -->\nLong texte.\n<!-- /details -->\nOutro.", "Intro.\nOutro."},
		{"details never closed", "Intro.\n <!-- details --> \nreste", "Intro."},
		{"code skipped", "Voici :\n```go\nx := 1\n```\nFini.", "Voici :\nFini."},
		{"tilde code skipped", "Voici :\n~~~\nx := 1\n~~~\nFini.", "Voici :\nFini."},
		{"inline markdown", "Le **fichier** `main.go` et [la doc](http://x).", "Le fichier main.go et la doc."},
		{"emphasis", "Un *mot* et un _autre_.", "Un mot et un autre."},
		{"bullets", "- un\n- deux", "un\ndeux"},
		{"numbers", "1. un\n2. deux", "un\ndeux"},
		{"blank lines merged", "a\n\n\n\nb", "a\nb"},
		{"headings are spoken", "## Résultat\nÇa marche.", "Résultat\nÇa marche."},
		{"edges trimmed", "\n\n  Bonjour.  \n\n", "Bonjour."},
	}
	for _, c := range cases {
		if got := spokenText(c.md, true); got != c.want {
			t.Errorf("%s: spokenText(%q, true) = %q, want %q", c.name, c.md, got, c.want)
		}
	}
}

func TestSpokenTextFallback(t *testing.T) {
	cases := []struct{ name, md, want string }{
		{"heading stops", "Premier.\nDeuxième.\n## Détails\nTroisième.", "Premier.\nDeuxième."},
		{"rule stops", "Avant.\n---\nAprès.", "Avant."},
		{"stars rule stops", "Avant.\n***\nAprès.", "Avant."},
		{"code first", "```\ncode\n```\nTexte.", ""},
		{"marker stops", "Intro.\n<!-- details -->\nx\n<!-- /details -->\nOutro.", "Intro."},
		{"table stops", "Voilà.\n| a |\n|---|\nAprès.", "Voilà."},
		{"inline markdown", "Le **fichier** `main.go`.\n```\nx\n```", "Le fichier main.go."},
	}
	for _, c := range cases {
		if got := spokenText(c.md, false); got != c.want {
			t.Errorf("%s: spokenText(%q, false) = %q, want %q", c.name, c.md, got, c.want)
		}
	}
}

func TestSentences(t *testing.T) {
	cases := []struct {
		text string
		want []string
	}{
		{"Un. Deux ! Trois ?", []string{"Un.", "Deux !", "Trois ?"}},
		{"On passe à 1.5 fois. Puis v0.3.2 sort.", []string{"On passe à 1.5 fois.", "Puis v0.3.2 sort."}},
		{"ligne un\nligne deux", []string{"ligne un", "ligne deux"}},
		{"Attends… Voilà.", []string{"Attends…", "Voilà."}},
		{"Des pommes, des poires, etc.", []string{"Des pommes, des poires, etc."}},
		{"Un.\n\n  \nDeux.", []string{"Un.", "Deux."}},
		{"", nil},
	}
	for _, c := range cases {
		if got := sentences(c.text); !slices.Equal(got, c.want) {
			t.Errorf("sentences(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}
