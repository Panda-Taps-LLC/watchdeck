package manifest

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestOverrideExecParses: an override's exec list takes absolute paths and
// paths under the home directory, in a v1 file and in a v2 skill subject.
func TestOverrideExecParses(t *testing.T) {
	want := []string{"/usr/bin/env", "~/.pyenv/shims/python3", "${HOME}/.pyenv/versions/3.12.1/bin/python3.12"}
	list := `["/usr/bin/env", "~/.pyenv/shims/python3", "${HOME}/.pyenv/versions/3.12.1/bin/python3.12"]`
	for name, src := range map[string]string{
		"v1": "version: 1\nskills:\n  pdf:\n    exec: " + list + "\n",
		"v2": "version: 2\nsubjects:\n  - {kind: skill, name: pdf, grant: {exec: " + list + "}}\n",
	} {
		o, err := ParseOverrides([]byte(src))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := o.Skills["pdf"].Exec; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: exec = %q, want %q", name, got, want)
		}
	}
}

// TestOverrideExecStrictErrors: a relative name, a glob, a variable other
// than the home directory, and a bare root are refused, and the error names
// the field and the rule, never the value (the project file is untrusted and
// the text reaches the hook's reason).
func TestOverrideExecStrictErrors(t *testing.T) {
	const evil = "EVIL| requested but not granted"
	for _, bad := range []string{
		"python3", "./bin/tool", "bin/" + evil, "${CWD}/tool", "${SKILL_DIR}/scripts/x", "${TMP}/x",
		"~", "~/", "/", "", "/usr/bin/pyth*n", "/usr/bin/../bin/env", "~user/bin/x", "/bin/a\nb",
	} {
		src := "version: 1\nskills:\n  pdf:\n    exec: [" + yamlString(bad) + "]\n"
		_, err := ParseOverrides([]byte(src))
		if err == nil {
			t.Errorf("exec %q accepted", bad)
			continue
		}
		if !strings.HasPrefix(err.Error(), "skills.pdf.exec[0]: ") {
			t.Errorf("exec %q: error %q does not name the field", bad, err)
		}
		if strings.Contains(err.Error(), "EVIL") || strings.Contains(err.Error(), "|") {
			t.Errorf("exec %q: error repeats the value: %q", bad, err)
		}
	}
}

func yamlString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}

// TestOverrideExecOnlyForSkills: a command subject and an MCP launch have no
// manifest, so nothing narrows their exec; an exec key there is refused
// instead of silently doing nothing.
func TestOverrideExecOnlyForSkills(t *testing.T) {
	for name, src := range map[string]string{
		"command": "version: 2\nsubjects:\n  - {kind: command, name: deploy, match: {argv0: [deploy]}, grant: {exec: [\"/bin/ls\"]}}\n",
		"mcp":     "version: 2\nsubjects:\n  - {kind: mcp, name: files, launch: {sandbox: true, grant: {exec: [\"/bin/ls\"]}}}\n",
	} {
		_, err := ParsePolicyFile([]byte(src))
		if err == nil || !strings.Contains(err.Error(), "grant.exec: only a skill's grant takes exec") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// The same subjects without exec parse.
	for name, src := range map[string]string{
		"command": "version: 2\nsubjects:\n  - {kind: command, name: deploy, match: {argv0: [deploy]}, grant: {network: all}}\n",
		"mcp":     "version: 2\nsubjects:\n  - {kind: mcp, name: files, launch: {sandbox: true, grant: {network: all}}}\n",
	} {
		if _, err := ParsePolicyFile([]byte(src)); err != nil {
			t.Errorf("%s without exec: %v", name, err)
		}
	}
}

// TestGrantExecUserOnly: the user file's exec entries reach the grant as
// ExecExtra (defaults, "*" and the skill's own block, normalised and
// deduped); the project file's are dropped and reported.
func TestGrantExecUserOnly(t *testing.T) {
	user := Overrides{
		Defaults: Override{Exec: []string{"/usr/bin/env"}},
		Skills: map[string]Override{
			"pdf":  {Exec: []string{"${HOME}/.pyenv/shims/python3", "/usr/bin/env/"}},
			"docx": {Exec: []string{"/opt/tool"}},
		},
	}
	project := Overrides{Skills: map[string]Override{"pdf": {Exec: []string{"/bin/sh"}}}}
	eff, ignored := Grant("pdf", user, project)
	if want := []string{"/usr/bin/env", "~/.pyenv/shims/python3"}; !reflect.DeepEqual(eff.ExecExtra, want) {
		t.Errorf("ExecExtra = %q, want %q", eff.ExecExtra, want)
	}
	if !eff.ExecAny || eff.Exec != nil {
		t.Errorf("the grant itself must stay exec any: ExecAny=%v Exec=%q", eff.ExecAny, eff.Exec)
	}
	if want := []string{"project override ignored: exec: /bin/sh (only the user override can grant this)"}; !reflect.DeepEqual(ignored, want) {
		t.Errorf("ignored = %q, want %q", ignored, want)
	}
	if got, want := eff.Summary(), "network=none write=${CWD},${TMP} env=PATH,HOME,LANG,TMPDIR exec+=/usr/bin/env,~/.pyenv/shims/python3"; got != want {
		t.Errorf("Summary = %q, want %q", got, want)
	}
	// Nothing set: the summary is the one it always was.
	if got := Default().Summary(); got != "network=none write=${CWD},${TMP} env=PATH,HOME,LANG,TMPDIR" {
		t.Errorf("Default().Summary() = %q", got)
	}
}

// TestClipAddsExecExtra: the user's extra programs join a manifest's exec
// list and change nothing for a skill that may run anything.
func TestClipAddsExecExtra(t *testing.T) {
	grant := Default()
	grant.ExecExtra = []string{"~/.pyenv/shims/python3", "/usr/bin/python3"}

	listed := mustParse(t, "version: 1\nexec: [\"/usr/bin/python3\", \"/bin/ls\"]\n")
	eff, ungranted := Clip(listed, grant)
	if eff.ExecAny {
		t.Fatal("a manifest's exec list must stay a list")
	}
	if want := []string{"/usr/bin/python3", "/bin/ls", "~/.pyenv/shims/python3"}; !reflect.DeepEqual(eff.Exec, want) {
		t.Errorf("Exec = %q, want %q", eff.Exec, want)
	}
	if len(ungranted) != 0 {
		t.Errorf("ungranted = %q", ungranted)
	}
	if got := eff.Summary(); !strings.HasSuffix(got, " exec=/usr/bin/python3,/bin/ls,~/.pyenv/shims/python3") || strings.Contains(got, "exec+=") {
		t.Errorf("Summary = %q", got)
	}
	// The result has them in its list and does not carry them on; the
	// grant's own view names them, for the dashboard's Grant box.
	if eff.ExecExtra != nil || eff.View().ExecExtra != nil {
		t.Errorf("clipped ExecExtra = %q, want none", eff.ExecExtra)
	}
	if got := grant.View().ExecExtra; !reflect.DeepEqual(got, grant.ExecExtra) {
		t.Errorf("grant view ExecExtra = %q", got)
	}

	// An empty list (run nothing but the shell's builtins) gains them too.
	none := mustParse(t, "version: 1\nexec: []\n")
	if eff, _ := Clip(none, grant); eff.ExecAny || !reflect.DeepEqual(eff.Exec, []string{"~/.pyenv/shims/python3", "/usr/bin/python3"}) {
		t.Errorf("empty list: ExecAny=%v Exec=%q", eff.ExecAny, eff.Exec)
	}

	// exec: any, and no exec key at all: still anything, no list appears.
	for _, src := range []string{"version: 1\nexec: any\n", "version: 1\n"} {
		eff, _ := Clip(mustParse(t, src), grant)
		if !eff.ExecAny || eff.Exec != nil || eff.ExecExtra != nil || strings.Contains(eff.Summary(), "exec") {
			t.Errorf("%q: ExecAny=%v Exec=%q ExecExtra=%q Summary=%q", src, eff.ExecAny, eff.Exec, eff.ExecExtra, eff.Summary())
		}
	}

	// Without extras the list is the manifest's own, as before.
	if eff, _ := Clip(listed, Default()); !reflect.DeepEqual(eff.Exec, []string{"/usr/bin/python3", "/bin/ls"}) {
		t.Errorf("no extras: Exec = %q", eff.Exec)
	}
	// The grant is not aliased.
	if !reflect.DeepEqual(grant.ExecExtra, []string{"~/.pyenv/shims/python3", "/usr/bin/python3"}) {
		t.Errorf("grant.ExecExtra changed: %q", grant.ExecExtra)
	}
}

// TestClipMarksUserExec: the entries of a restricted list that are there
// only because the user override added them are marked in ExecUser, so run
// can refuse one the sandboxed script could change. A program the manifest
// lists itself is the manifest's, even when the user added it too; with
// exec unrestricted nothing is marked. Intersect keeps a mark from either
// side for a program both lists still hold.
func TestClipMarksUserExec(t *testing.T) {
	grant := Default()
	grant.ExecExtra = []string{"/opt/tool", "~/.pyenv/versions/3.12.1/bin/python3"}
	listed := mustParse(t, "version: 1\nexec: [\"/usr/bin/python3\", \"/opt/tool\"]\n")
	eff, _ := Clip(listed, grant)
	if want := []string{"/usr/bin/python3", "/opt/tool", "~/.pyenv/versions/3.12.1/bin/python3"}; !reflect.DeepEqual(eff.Exec, want) {
		t.Fatalf("Exec = %q, want %q", eff.Exec, want)
	}
	if want := []string{"~/.pyenv/versions/3.12.1/bin/python3"}; !reflect.DeepEqual(eff.ExecUser, want) {
		t.Errorf("ExecUser = %q, want %q", eff.ExecUser, want)
	}
	// ${HOME} and ~ are one spelling after normalisation.
	g2 := Default()
	g2.ExecExtra = []string{"${HOME}/bin/py"}
	if eff, _ := Clip(mustParse(t, "version: 1\nexec: []\n"), g2); !reflect.DeepEqual(eff.ExecUser, []string{"~/bin/py"}) {
		t.Errorf("empty list: ExecUser = %q", eff.ExecUser)
	}
	for _, src := range []string{"version: 1\nexec: any\n", "version: 1\n"} {
		if eff, _ := Clip(mustParse(t, src), grant); eff.ExecUser != nil {
			t.Errorf("%q: ExecUser = %q, want none", src, eff.ExecUser)
		}
	}
	if eff, _ := Clip(listed, Default()); eff.ExecUser != nil {
		t.Errorf("no extras: ExecUser = %q", eff.ExecUser)
	}
	// The mark survives a copy and does not alias.
	c := eff.clone()
	c.ExecUser[0] = "/changed"
	if eff.ExecUser[0] == "/changed" {
		t.Error("clone aliases ExecUser")
	}

	// Two skills: a program one list holds from the manifest and the other
	// only from the user's override runs only because of the override.
	other := Default()
	other.ExecExtra = []string{"/usr/bin/python3"}
	a, _ := Clip(mustParse(t, "version: 1\nexec: [\"/usr/bin/python3\", \"/bin/ls\"]\n"), Default())
	b, _ := Clip(mustParse(t, "version: 1\nexec: [\"/bin/ls\"]\n"), other)
	got := Intersect(a, b)
	if !reflect.DeepEqual(got.Exec, []string{"/usr/bin/python3", "/bin/ls"}) || !reflect.DeepEqual(got.ExecUser, []string{"/usr/bin/python3"}) {
		t.Errorf("Intersect: Exec=%q ExecUser=%q", got.Exec, got.ExecUser)
	}
	// A marked program the other list does not hold leaves with it.
	b2, _ := Clip(mustParse(t, "version: 1\nexec: [\"/bin/ls\"]\n"), Default())
	if got := Intersect(eff, b2); len(got.ExecUser) != 0 {
		t.Errorf("Intersect kept a mark for a program not in the list: %q", got.ExecUser)
	}
	// exec any on one side: the other side's list and marks stand.
	if got := Intersect(Default(), eff); !reflect.DeepEqual(got.ExecUser, eff.ExecUser) {
		t.Errorf("Intersect with exec any: ExecUser=%q", got.ExecUser)
	}
}

// TestIntersectKeepsOnlySharedExec: a run that touches two skills gets a
// program only when every skill that restricts exec has it, so an extra for
// one skill does not widen the other.
func TestIntersectKeepsOnlySharedExec(t *testing.T) {
	with := Default()
	with.ExecExtra = []string{"/opt/shim"}
	a, _ := Clip(mustParse(t, "version: 1\nexec: [\"/bin/ls\"]\n"), with)
	b, _ := Clip(mustParse(t, "version: 1\nexec: [\"/bin/ls\"]\n"), Default())
	if got := Intersect(a, b); got.ExecAny || !reflect.DeepEqual(got.Exec, []string{"/bin/ls"}) {
		t.Errorf("Intersect = ExecAny %v Exec %q, want only /bin/ls", got.ExecAny, got.Exec)
	}
	b2, _ := Clip(mustParse(t, "version: 1\nexec: [\"/bin/ls\"]\n"), with)
	if got := Intersect(a, b2); !reflect.DeepEqual(got.Exec, []string{"/bin/ls", "/opt/shim"}) {
		t.Errorf("Intersect with the extra on both = %q", got.Exec)
	}
}

// TestApplyExecEdit: allow --exec and --remove-exec through Apply; the
// rendered file parses back to the same block, a repeat is no change, and a
// relative name is refused with nothing changed.
func TestApplyExecEdit(t *testing.T) {
	o, changed, err := Apply(Overrides{}, "pdf", Edit{AddExec: []string{"/usr/bin/env", "~/.pyenv/shims/python3"}})
	if err != nil || !changed {
		t.Fatalf("add: changed=%v err=%v", changed, err)
	}
	if got := o.Skills["pdf"].Exec; !reflect.DeepEqual(got, []string{"/usr/bin/env", "~/.pyenv/shims/python3"}) {
		t.Fatalf("exec = %q", got)
	}
	text := RenderOverrides(o)
	if !strings.Contains(text, `    exec: ["/usr/bin/env", "~/.pyenv/shims/python3"]`+"\n") {
		t.Errorf("rendered:\n%s", text)
	}
	back, err := ParseOverrides([]byte(text))
	if err != nil || !reflect.DeepEqual(back, o) {
		t.Errorf("round trip: %v\n%+v\n%+v", err, back, o)
	}
	// The same program under another spelling of home is no change.
	if _, changed, err := Apply(o, "pdf", Edit{AddExec: []string{"${HOME}/.pyenv/shims/python3", "/usr/bin/env/"}}); err != nil || changed {
		t.Errorf("repeat: changed=%v err=%v", changed, err)
	}
	// Remove one; removing the last deletes the block.
	o2, changed, err := Apply(o, "pdf", Edit{RemoveExec: []string{"${HOME}/.pyenv/shims/python3"}})
	if err != nil || !changed || !reflect.DeepEqual(o2.Skills["pdf"].Exec, []string{"/usr/bin/env"}) {
		t.Fatalf("remove: changed=%v err=%v exec=%q", changed, err, o2.Skills["pdf"].Exec)
	}
	o3, changed, err := Apply(o2, "pdf", Edit{RemoveExec: []string{"/usr/bin/env"}})
	if err != nil || !changed || len(o3.Skills) != 0 {
		t.Fatalf("remove last: changed=%v err=%v skills=%+v", changed, err, o3.Skills)
	}
	if _, changed, err := Apply(o3, "pdf", Edit{RemoveExec: []string{"/usr/bin/env"}}); err != nil || changed {
		t.Errorf("remove an absent program: changed=%v err=%v", changed, err)
	}
	// A relative name is never rooted at the project.
	out, changed, err := Apply(o, "pdf", Edit{AddExec: []string{"python3"}})
	if err == nil || changed || !reflect.DeepEqual(out, o) {
		t.Errorf("relative: changed=%v err=%v", changed, err)
	}
	if err != nil && strings.Contains(err.Error(), "python3") {
		t.Errorf("the error repeats the value: %v", err)
	}
	// "*" edits the defaults block.
	d, _, err := Apply(Overrides{}, "*", Edit{AddExec: []string{"/usr/bin/env"}})
	if err != nil || !reflect.DeepEqual(d.Defaults.Exec, []string{"/usr/bin/env"}) {
		t.Errorf("defaults: %v %+v", err, d.Defaults)
	}
	if (Edit{AddExec: []string{"/x"}}).Empty() || (Edit{RemoveExec: []string{"/x"}}).Empty() {
		t.Error("an exec edit reads as empty")
	}
}

// TestExecEditHomeSpellings: with the person's home in the edit, an entry
// stored under ~ is removed by the same path spelled with the home (what an
// unquoted `--remove-exec ~/...` reaches the program as), and the other way
// round; adding a program in the other spelling is no change. Without a
// home only the normalised spellings (~ and ${HOME}) match.
func TestExecEditHomeSpellings(t *testing.T) {
	const home = "/home/me"
	tilde := Overrides{Skills: map[string]Override{"pdf": {Exec: []string{"~/.pyenv/shims/python3", "/usr/bin/env"}}}}
	for _, h := range []string{home, home + "/"} {
		o, changed, err := Apply(tilde, "pdf", Edit{RemoveExec: []string{home + "/.pyenv/shims/python3"}, Home: h})
		if err != nil || !changed || !reflect.DeepEqual(o.Skills["pdf"].Exec, []string{"/usr/bin/env"}) {
			t.Errorf("home %q: ~ entry by its expanded spelling: changed=%v err=%v exec=%q", h, changed, err, o.Skills["pdf"].Exec)
		}
	}
	abs := Overrides{Skills: map[string]Override{"pdf": {Exec: []string{home + "/bin/py"}}}}
	if o, changed, err := Apply(abs, "pdf", Edit{RemoveExec: []string{"~/bin/py"}, Home: home}); err != nil || !changed || len(o.Skills) != 0 {
		t.Errorf("expanded entry by its ~ spelling: changed=%v err=%v skills=%+v", changed, err, o.Skills)
	}
	if o, changed, err := Apply(abs, "pdf", Edit{RemoveExec: []string{"${HOME}/bin/py"}, Home: home}); err != nil || !changed || len(o.Skills) != 0 {
		t.Errorf("expanded entry by its ${HOME} spelling: changed=%v err=%v skills=%+v", changed, err, o.Skills)
	}
	// Adding the other spelling of a listed program is no change.
	if _, changed, err := Apply(tilde, "pdf", Edit{AddExec: []string{home + "/.pyenv/shims/python3"}, Home: home}); err != nil || changed {
		t.Errorf("add the expanded spelling: changed=%v err=%v", changed, err)
	}
	if _, changed, err := Apply(abs, "pdf", Edit{AddExec: []string{"~/bin/py"}, Home: home}); err != nil || changed {
		t.Errorf("add the ~ spelling: changed=%v err=%v", changed, err)
	}
	// Without a home the two spellings are two programs; a path that only
	// starts like the home is another program either way.
	if _, changed, err := Apply(tilde, "pdf", Edit{RemoveExec: []string{home + "/.pyenv/shims/python3"}}); err != nil || changed {
		t.Errorf("no home: changed=%v err=%v", changed, err)
	}
	if _, changed, err := Apply(abs, "pdf", Edit{RemoveExec: []string{"~/bin/py"}, Home: "/home/m"}); err != nil || changed {
		t.Errorf("another home: changed=%v err=%v", changed, err)
	}
}

// TestAllowCommandExec: the CLI line for an exec edit, flags in the
// documented order.
func TestAllowCommandExec(t *testing.T) {
	yes := true
	cmd, ok := AllowCommand("pdf", Edit{AddWrite: []string{"${CWD}/out"}, AddExec: []string{"/usr/bin/env", "~/my tools/py"}, RemoveExec: []string{"/bin/ls"}, Caches: &yes})
	want := `watchdeck allow pdf --write '${CWD}/out' --exec /usr/bin/env --exec '~/my tools/py' --remove-exec /bin/ls --caches`
	if !ok || cmd != want {
		t.Errorf("AllowCommand = %q %v, want %q", cmd, ok, want)
	}
}

// TestTemporaryGrantExec: a timed grant may carry exec (allow --exec --for);
// it is in the skill view while in force and gone afterwards.
func TestTemporaryGrantExec(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	src := tempFile(
		"  - id: \"t-00000001\"\n    kind: grant\n    skill: \"canary\"\n    grant: {exec: [\"/opt/shim\"]}\n" +
			"    until: \"" + rfc(now.Add(30*time.Minute)) + "\"\n    added: \"" + rfc(now.Add(-30*time.Minute)) + "\"\n")
	f, err := ParsePolicyFile([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if got := SkillOverridesAt(now, &f).Skills["canary"].Exec; !reflect.DeepEqual(got, []string{"/opt/shim"}) {
		t.Errorf("in force: exec = %q", got)
	}
	if got := SkillOverridesAt(now.Add(time.Hour), &f).Skills["canary"].Exec; len(got) != 0 {
		t.Errorf("after it ended: exec = %q", got)
	}
	// A project file's exec is parsed and then dropped by Widen; a relative
	// entry in a timed grant is refused like any other.
	bad := tempFile("  - id: \"t-00000001\"\n    kind: grant\n    skill: \"canary\"\n    grant: {exec: [\"shim\"]}\n" +
		"    until: \"" + rfc(now.Add(30*time.Minute)) + "\"\n    added: \"" + rfc(now.Add(-30*time.Minute)) + "\"\n")
	if _, err := ParsePolicyFile([]byte(bad)); err == nil || !strings.Contains(err.Error(), "grant.exec[0]: must be an absolute path or start with ~/") {
		t.Errorf("relative exec in a temporary: %v", err)
	}
}
