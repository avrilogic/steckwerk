package l10n

import (
	"errors"
	"fmt"
	"testing"
)

func TestLanguage(t *testing.T) {
	t.Cleanup(func() { _ = Set(EN) })
	if Get() != EN || T("yes", "ja") != "yes" {
		t.Fatal("English is not the default")
	}
	if Set("fr") == nil {
		t.Error("French accepted")
	}
	text := F("%d devices", "%d Geräte", 2)
	gone := Error{"gone", "weg"}
	if err := Set(DE); err != nil {
		t.Fatal(err)
	}
	if Get() != DE || T("yes", "ja") != "ja" || text.String() != "2 Geräte" || gone.Error() != "weg" {
		t.Error("German is not used")
	}
	if !errors.Is(fmt.Errorf("wrapped: %w", gone), Error{"gone", "weg"}) {
		t.Error("Error does not work with errors.Is")
	}
}
