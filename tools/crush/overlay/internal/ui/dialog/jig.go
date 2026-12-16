package dialog

import (
	"os"
	"strings"

	"charm.land/bubbles/v2/help"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

func JigHelp(s *styles.Styles, keys help.KeyMap, width int) string {
	h := help.New()
	h.Styles = s.DialogHelpStyles()
	return renderDialogHelp(s, &h, keys, width)
}

// Keep the workflow command visible while typing arguments after slash.
func (c *Commands) jigFilter(value string) string {
	if _, ok := os.LookupEnv("JIG_HOST_STATE"); ok && c.selected == SystemCommands {
		if v := strings.Fields(value); len(v) > 0 && v[0] == "jig" {
			return "jig"
		}
	}
	return value
}
