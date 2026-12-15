package chat

import (
	"slices"
	"testing"

	"golang.org/x/text/language"
)

func TestServerTranslation(t *testing.T) {
	cases := []struct {
		format string
		args   []any
		want   string
	}{
		{"%v, %v, %v...", []any{"1", "2", "3"}, "§r1, 2, 3..."},
		{"%v joined", []any{"Temm"}, "§rTemm joined"},
		{"%d kills", []any{10}, "§r10 kills"},
		{"Progress: %d%%", []any{50}, "§rProgress: 50%"},
		{"%[2]v %[1]v", []any{"1", "2"}, "§r2 1"},
		{"Welcome", nil, "§rWelcome"},
	}

	for _, c := range cases {
		t.Run(c.format, func(t *testing.T) {
			tr := TranslateServer(str(c.format), len(c.args), c.format).F(c.args...)

			if got := tr.Resolve(language.English); got != c.want {
				t.Errorf("Resolve() = %q, want %q", got, c.want)
			}

			if len(tr.Params(language.English)) != 0 {
				t.Error("Server translation returned client parameters")
			}
		})
	}
}

func TestClientTranslation(t *testing.T) {
	for _, key := range []string{
		"%multiplayer.player.joined",
		"%vendor.message",
		"%v.message",
		"%2 %1",
	} {
		tr := Translate(str(key), 2, "%v %v").F("1", "2")

		if got := tr.Resolve(language.English); got != "§r"+key {
			t.Errorf("Resolve() = %q, want %q", got, "§r"+key)
		}

		if !slices.Equal(tr.Params(language.English), []string{"1", "2"}) {
			t.Error("Client parameters were modified")
		}
	}
}

func TestServerTranslationFallback(t *testing.T) {
	tr := TranslateServer(str("%v joined"), 1, "%v joined").F("Temm")

	if got := tr.String(); got != "§rTemm joined" {
		t.Errorf("Unexpected fallback: %q", got)
	}
}

func TestServerTranslationColour(t *testing.T) {
	tr := TranslateServer(str("Hello, %v"), 1, "Hello, %v").
		Enc("<yellow>%v</yellow>").
		F("<red>name</red>")

	want := "§r§eHello, <red>name</red>§r"

	if got := tr.Resolve(language.English); got != want {
		t.Errorf("Resolve() = %q, want %q", got, want)
	}
	if got := tr.String(); got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}

type localisedResolver struct{}

func (localisedResolver) Resolve(l language.Tag) string {
	if l == language.Russian {
		return "Привет, %v"
	}
	return "Hello, %v"
}

func TestServerTranslationLocale(t *testing.T) {
	tr := TranslateServer(localisedResolver{}, 1, "Hello, %v").F("name")

	if got := tr.Resolve(language.English); got != "§rHello, name" {
		t.Errorf("Unexpected English translation: %q", got)
	}
	if got := tr.Resolve(language.Russian); got != "§rПривет, name" {
		t.Errorf("Unexpected Russian translation: %q", got)
	}
}

func TestServerTranslationNested(t *testing.T) {
	nested := TranslateServer(str("Welcome"), 0, "Welcome")
	outer := TranslateServer(str("Message: %v"), 1, "Message: %v")

	want := "§rMessage: §rWelcome"

	if got := outer.F(nested).Resolve(language.English); got != want {
		t.Errorf("Resolve() = %q, want %q", got, want)
	}
}
