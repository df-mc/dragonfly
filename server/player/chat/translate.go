package chat

import (
	"fmt"

	"github.com/sandertv/gophertunnel/minecraft/text"
	"golang.org/x/text/language"
)

// https://github.com/Mojang/bedrock-samples/blob/main/resource_pack/texts/en_GB.lang

var MessageJoin = Translate(str("%multiplayer.player.joined"), 1, `%v joined the game`).Enc("<yellow>%v</yellow>")
var MessageQuit = Translate(str("%multiplayer.player.left"), 1, `%v left the game`).Enc("<yellow>%v</yellow>")
var MessageServerDisconnect = Translate(str("%disconnect.disconnected"), 0, `Disconnected by Server`).Enc("<yellow>%v</yellow>")

var MessageBedTooFar = Translate(str("%tile.bed.tooFar"), 0, `Bed is too far away`).Enc("<grey>%v</grey>")
var MessageBedObstructed = Translate(str("%tile.bed.obstructed"), 0, `Bed is obstructed`).Enc("<grey>%v</grey>")
var MessageRespawnPointSet = Translate(str("%tile.bed.respawnSet"), 0, `Respawn point set`).Enc("<grey>%v</grey>")
var MessageNoSleep = Translate(str("%tile.bed.noSleep"), 0, `You can only sleep at night and during thunderstorms`).Enc("<grey>%v</grey>")
var MessageBedIsOccupied = Translate(str("%tile.bed.occupied"), 0, `This bed is occupied`).Enc("<grey>%v</grey>")
var MessageSleeping = Translate(str("%chat.type.sleeping"), 2, `%v is sleeping in a bed. To skip to dawn, %v more users need to sleep in beds at the same time.`)
var MessageSkippingNight = Translate(str("%multiplayer.playersSkippingNight"), 0, `Sleeping through this night`)
var MessageBedNotValid = Translate(str("%tile.bed.notValid"), 0, `Your home bed was missing or obstructed`)

type str string

// Resolve returns the translation identifier as a string.
func (s str) Resolve(language.Tag) string { return string(s) }

// TranslationString is a value that can resolve a translated version of itself
// for a language.Tag passed.
type TranslationString interface {
	// Resolve finds a suitable translated version for a translation string for
	// a specific language.Tag.
	Resolve(l language.Tag) string
}

// Translate returns a Translation for a TranslationString. The required number
// of parameters specifies how many arguments may be passed to Translation.F.
// The fallback string should be a 'standard' translation of the string, which
// is used when translation.String is called on the translation that results
// from a call to Translation.F. This fallback string should have as many
// formatting identifiers (like in fmt.Sprintf) as the number of params.
func Translate(str TranslationString, params int, fallback string) Translation {
	return Translation{str: str, params: params, fallback: fallback, format: "%v"}
}

// TranslateServer returns a Translation resolved and parameterised on the
// server rather than by the client. The TranslationString must resolve to a
// format string compatible with fmt.Sprintf. Client-side translation identifiers
// are not resolved by the server.
// The parameters and fallback work as described in Translate.
func TranslateServer(str TranslationString, params int, fallback string) Translation {
	t := Translate(str, params, fallback)
	t.serverSide = true
	return t
}

// Translation represents a TranslationString with additional formatting, that
// may be filled out by calling F on it with a list of arguments for the
// translation.
type Translation struct {
	str        TranslationString
	format     string
	params     int
	fallback   string
	serverSide bool
}

// ServerSide reports whether translation parameters are formatted on the server.
func (t Translation) ServerSide() bool {
	return t.serverSide
}

// Zero returns false if a Translation was not created using Translate or
// Untranslated.
func (t Translation) Zero() bool {
	return t.format == ""
}

// Enc encapsulates the translation string into the format passed. This format
// should have exactly one formatting identifier, %v, to specify where the
// translation string should go, such as 'translation: %v'.
// Enc accepts colouring formats parsed by text.Colourf.
func (t Translation) Enc(format string) Translation {
	t.format = format
	return t
}

// Resolve passes 0 arguments to the translation and resolves the translation
// string for the language passed. It is equal to calling t.F().Resolve(l).
// Resolve panics if the Translation requires at least 1 argument.
func (t Translation) Resolve(l language.Tag) string {
	return t.F().Resolve(l)
}

// F takes arguments for a translation string passed and returns a filled out
// translation that may be sent to players. The number of arguments passed must
// be exactly equal to the number specified in Translate. If not, F will panic.
// Arguments passed are converted to strings using fmt.Sprint(). Exceptions are
// made for argument values of the type TranslationString, Translation and
// translation, which are resolved based on the Translator's language.
// For translations created using TranslateServer, argument types are preserved
// for formatting using fmt.Sprintf, except for resolved TranslationString values.
// Translations used as arguments should not require any parameters.
func (t Translation) F(a ...any) translation {
	if len(a) != t.params {
		panic(fmt.Sprintf("translation '%v' requires exactly %v parameters, got %v", t.format, t.params, len(a)))
	}
	return translation{t: t, params: a}
}

// translation is a translation string with its arguments filled out. Resolve may
// be called to obtain the translated version of the translation string and
// Params may be called to obtain the parameters passed in Translation.F.
// translation implements the fmt.Stringer and error interfaces.
type translation struct {
	t      Translation
	params []any
}

// Resolve translates the TranslationString of the translation to the language
// passed and returns it.
func (t translation) Resolve(l language.Tag) string {
	resolved := t.t.str.Resolve(l)
	if t.t.serverSide {
		args := make([]any, len(t.params))
		for i, arg := range t.params {
			if str, ok := arg.(TranslationString); ok {
				arg = str.Resolve(l)
			}
			args[i] = arg
		}
		return fmt.Sprintf(text.Colourf(t.t.format, resolved), args...)
	}
	return text.Colourf(t.t.format, resolved)
}

// Params returns a slice of values that are used to parameterise the
// translation returned by Resolve.
func (t translation) Params(l language.Tag) []string {
	if t.t.serverSide {
		return nil
	}
	params := make([]string, len(t.params))
	for i, arg := range t.params {
		if str, ok := arg.(TranslationString); ok {
			params[i] = str.Resolve(l)
			continue
		}
		params[i] = fmt.Sprint(arg)
	}
	return params
}

// String formats and returns the fallback value of the translation.
func (t translation) String() string {
	return fmt.Sprintf(text.Colourf(t.t.format, t.t.fallback), t.params...)
}

// Error formats and returns the fallback value of the translation.
func (t translation) Error() string {
	return t.String()
}
