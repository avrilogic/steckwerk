// Package l10n picks between the English and the German text of a message.
// The language is one setting for the whole process; English is the default.
package l10n

import (
	"fmt"
	"sync/atomic"
)

const (
	EN = "en"
	DE = "de"
)

var german atomic.Bool

// Set changes the language. Anything but "en" or "de" is refused.
func Set(lang string) error {
	switch lang {
	case EN:
		german.Store(false)
	case DE:
		german.Store(true)
	default:
		return fmt.Errorf("unknown language %q, use en or de", lang)
	}
	return nil
}

// Get returns "en" or "de".
func Get() string {
	if german.Load() {
		return DE
	}
	return EN
}

// T returns the text in the current language.
func T(en, de string) string {
	if german.Load() {
		return de
	}
	return en
}

// Text is a message in both languages, for things that are kept and shown
// later, when the language may have changed.
type Text struct{ EN, DE string }

// F formats both texts with the same arguments.
func F(en, de string, args ...any) Text {
	return Text{fmt.Sprintf(en, args...), fmt.Sprintf(de, args...)}
}

// String returns the text in the current language.
func (t Text) String() string { return T(t.EN, t.DE) }

// Error is an error whose text follows the language. It is comparable, so a
// variable of it works with errors.Is.
type Error struct{ EN, DE string }

func (e Error) Error() string { return T(e.EN, e.DE) }
