package catalog

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKeyActionNamesEachCode(t *testing.T) {
	for code, want := range map[string]string{
		"a": "no action", "r": "restrict", "c": "cascade", "n": "set null", "d": "set default",
	} {
		t.Run(want, func(t *testing.T) {
			action, err := keyAction(code)

			require.NoError(t, err)
			assert.Equal(t, want, action)
		})
	}
}

func TestKeyActionRefusesAnUnknownCode(t *testing.T) {
	_, err := keyAction("x")

	assert.ErrorContains(t, err, "unknown action")
}
