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
		if v := strings.Fields(value); len(v) > 0 && v[0] == "jig" && !jigMenuQuery(value) {
			return "jig"
		}
	}
	return value
}

func jigMenuQuery(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "jig status", "jig define", "jig select":
		return true
	}
	return false
}

func (c *Commands) jigCommands() []*CommandItem {
	t := c.com.Styles
	return []*CommandItem{
		NewCommandItem(t, "jig", "Jig Status", "", ActionJig("/jig")),
		NewCommandItem(t, "jig_define", "Jig · 定义工作流", "", ActionJig("/jig define")).WithAliases("jig define"),
		NewCommandItem(t, "jig_select", "Jig · 选择工作流", "", ActionJig("/jig select")).WithAliases("jig select"),
	}
}
