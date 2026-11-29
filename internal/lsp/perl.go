package lsp

import "strings"

// perlConfigSettings keeps perlcritic, perltidy and perlimports from
// running (each loads plugins a tree's profile names) and turns on the
// progress report WaitReady waits for: symbols for a file exist only once
// its `perl -c` pass is done. That pass is what resolves symbols across
// files, and it runs the file's BEGIN blocks and the modules it uses.
func perlConfigSettings(string, string) map[string]any {
	return map[string]any{"perlnavigator": map[string]any{
		"perlcriticEnabled":      false,
		"perltidyEnabled":        false,
		"perlimportsLintEnabled": false,
		"perlimportsTidyEnabled": false,
		"enableProgress":         true,
	}}
}

// perlExtraRoots is the PATH perl's @INC, where core and installed modules
// live.
func perlExtraRoots(_ string, run Run) []PeekRoot {
	out, err := run("perl", "-e", `print "$_\n" for @INC`)
	if err != nil {
		return nil
	}
	var roots []PeekRoot
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if dir := strings.TrimSpace(line); dir != "" && isDir(dir) {
			roots = append(roots, PeekRoot{Path: dir, Label: "$PERL_INC", LocalEnv: true})
		}
	}
	if len(roots) == 0 {
		return nil
	}
	return roots
}
