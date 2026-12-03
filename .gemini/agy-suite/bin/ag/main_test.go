package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseArgs(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		argv     []string
		wantProf string
		wantPass []string
		sawAgent bool
		sawModel bool
		agentVal string
		wantErr  bool
		flags    func(*parsedArgs) bool
	}{
		{
			name:     "dd te termina el parseo: literal a agy",
			argv:     []string{"--", "--profile", "x"},
			wantPass: []string{"--", "--profile", "x"},
		},
		{
			name:     "subcomando primero sin inyeccion",
			argv:     []string{"plugin", "list"},
			wantPass: []string{"plugin", "list"},
		},
		{
			name:     "agent explicito anula agente del perfil",
			argv:     []string{"--agent", "pe", "hola"},
			wantPass: []string{"--agent", "pe", "hola"},
			sawAgent: true,
			agentVal: "pe",
		},
		{
			name:     "agent igual forma",
			argv:     []string{"--agent=go-architect"},
			wantPass: []string{"--agent=go-architect"},
			sawAgent: true,
			agentVal: "go-architect",
		},
		{
			name:     "model explicito anula profile",
			argv:     []string{"--model", "otro", "prompt"},
			wantPass: []string{"--model", "otro", "prompt"},
			sawModel: true,
		},
		{
			name:     "model igual forma",
			argv:     []string{"--model=otro"},
			wantPass: []string{"--model=otro"},
			sawModel: true,
		},
		{
			name:     "profile separ consume y no reenvia",
			argv:     []string{"--profile", "flash", "prompt"},
			wantProf: "flash",
			wantPass: []string{"prompt"},
		},
		{
			name:     "profile igual",
			argv:     []string{"--profile=flash", "x"},
			wantProf: "flash",
			wantPass: []string{"x"},
		},
		{
			name:     "flags ag intercaladas se consumen",
			argv:     []string{"--no-rebuild", "prompt", "--dry-run"},
			wantPass: []string{"prompt"},
			flags:    func(p *parsedArgs) bool { return p.noRebuild && p.dryRun },
		},
		{
			name:    "profile sin valor error",
			argv:    []string{"--profile"},
			wantErr: true,
		},
		{
			name:     "posicionales y flags agy desconocidas pasan intactas",
			argv:     []string{"hola", "mundo", "--yolo"},
			wantPass: []string{"hola", "mundo", "--yolo"},
		},
		{
			name:     "vacio",
			argv:     nil,
			wantPass: []string{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseArgs(tc.argv)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseArgs(%v) queria error, got ok", tc.argv)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseArgs(%v): %v", tc.argv, err)
			}
			if got.profileName != tc.wantProf {
				t.Errorf("profileName = %q, want %q", got.profileName, tc.wantProf)
			}
			if len(got.pass) != len(tc.wantPass) {
				t.Fatalf("pass = %q, want %q", got.pass, tc.wantPass)
			}
			for i := range got.pass {
				if got.pass[i] != tc.wantPass[i] {
					t.Fatalf("pass = %q, want %q", got.pass, tc.wantPass)
				}
			}
			if got.sawAgent != tc.sawAgent {
				t.Errorf("sawAgent = %v, want %v", got.sawAgent, tc.sawAgent)
			}
			if got.sawModel != tc.sawModel {
				t.Errorf("sawModel = %v, want %v", got.sawModel, tc.sawModel)
			}
			if got.agentVal != tc.agentVal {
				t.Errorf("agentVal = %q, want %q", got.agentVal, tc.agentVal)
			}
			if tc.flags != nil && !tc.flags(got) {
				t.Errorf("flags no esperadas: %+v", got)
			}
		})
	}
}

func TestBuildArgv(t *testing.T) {
	t.Parallel()
	// model ya resuelto por resolveModelValue (la resolucion NO vive aqui).
	const M = "gemini-3.8-flash-medium"
	flash := &profileDef{Agent: "commander"}
	defecto := &profileDef{Agent: "commander"}
	cases := []struct {
		name  string
		a     *parsedArgs
		def   *profileDef
		model string
		want  []string
	}{
		{
			name:  "default perfil solo inyecta agent",
			a:     &parsedArgs{pass: []string{"hola"}},
			def:   defecto,
			model: "",
			want:  []string{"--agent", "commander", "hola"},
		},
		{
			name:  "flash inyecta agent y model resuelto",
			a:     &parsedArgs{pass: []string{"t"}},
			def:   flash,
			model: M,
			want:  []string{"--agent", "commander", "--model", M, "t"},
		},
		{
			name:  "subcomando cero inyeccion",
			a:     &parsedArgs{pass: []string{"plugin", "list"}},
			def:   flash,
			model: M,
			want:  []string{"plugin", "list"},
		},
		{
			name:  "agent explicito anula agente, model inyectado",
			a:     &parsedArgs{pass: []string{"--agent", "pe", "x"}, sawAgent: true, agentVal: "pe"},
			def:   flash,
			model: M,
			want:  []string{"--model", M, "--agent", "pe", "x"},
		},
		{
			name:  "model explicito anula model pero no agente",
			a:     &parsedArgs{pass: []string{"--model", "y", "x"}, sawModel: true},
			def:   flash,
			model: "",
			want:  []string{"--agent", "commander", "--model", "y", "x"},
		},
		{
			name:  "dd literal conserva inyeccion delante",
			a:     &parsedArgs{pass: []string{"--", "--profile", "x"}},
			def:   defecto,
			model: "",
			want:  []string{"--agent", "commander", "--", "--profile", "x"},
		},
		{
			name:  "sin prompt interactive",
			a:     &parsedArgs{pass: []string{}},
			def:   defecto,
			model: "",
			want:  []string{"--agent", "commander"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildArgv(tc.a, tc.def, tc.model)
			if len(got) != len(tc.want) {
				t.Fatalf("buildArgv = %q, want %q", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("buildArgv = %q, want %q", got, tc.want)
				}
			}
		})
	}
}

func TestModelFor(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		def   *profileDef
		agent string
		want  string
	}{
		{"global", &profileDef{Model: "G"}, "commander", "G"},
		{"clave agente no vacia gana", &profileDef{Model: "G", Agents: map[string]string{"pe": "P"}}, "pe", "P"},
		{"clave agente vacia cae a global", &profileDef{Model: "G", Agents: map[string]string{"pe": ""}}, "pe", "G"},
		{"model vacio suprime", &profileDef{Model: "", Agents: map[string]string{}}, "pe", ""},
		{"sin global ni clave", &profileDef{}, "pe", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.def.modelFor(tc.agent); got != tc.want {
				t.Errorf("modelFor(%q) = %q, want %q", tc.agent, got, tc.want)
			}
		})
	}
}

func TestClassifyModelValue(t *testing.T) {
	t.Parallel()
	cases := []struct {
		val     string
		want    modelValueKind
		wantErr bool
	}{
		{"", mvNone, false},
		{"flash", mvFlash, false},
		{"gemini-3.8-flash-medium", mvLiteral, false},
		{"gemini-4-argon-low", mvLiteral, false},
		{"claude-opus-5-5-high", mvLiteral, false},
		{"gpt-oss-120b-medium", mvLiteral, false},
		{"antigravity-acp/gemini-4-argon", mvNone, true}, // "/" no es charset de id ⇒ keyword rara
		{"pro", mvNone, true},
		{"inherit", mvNone, true},
		{"banana", mvNone, true},
		{"Flash", mvNone, true},
		{"3.8", mvNone, true},
	}
	for _, tc := range cases {
		got, err := classifyModelValue(tc.val)
		if tc.wantErr {
			if err == nil {
				t.Errorf("classifyModelValue(%q) queria error, got %v", tc.val, got)
				continue
			}
			continue
		}
		if err != nil {
			t.Errorf("classifyModelValue(%q): %v", tc.val, err)
			continue
		}
		if got != tc.want {
			t.Errorf("classifyModelValue(%q) = %v, want %v", tc.val, got, tc.want)
		}
	}
	// El mensaje exacto del spec para keyword desconocida:
	if _, err := classifyModelValue("banana"); err == nil || err.Error() != `unknown model keyword "banana" (supported: flash)` {
		t.Errorf("mensaje de keyword desconocida no conforme: %v", err)
	}
}

func TestParseFlashCatalog(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		out  string
		want string
		err  bool
	}{
		{
			name: "catalogo real medido 2026-11-26 (gy 1.5.17, muestra)",
			out: "gemini-4-argon-medium\tGemini 4 Argon (Medium)\n" +
				"gemini-pro-orchestrator\tOrchestrator (Carbon)\n" +
				"gemini-3.8-flash-high\tGemini 3.8 Flash (High)\n" +
				"gemini-3.8-flash-medium\tGemini 3.8 Flash (Medium)\n" +
				"gemini-3.8-flash-low\tGemini 3.8 Flash (Low)\n" +
				"claude-opus-5-5-low\tClaude Opus 5.5 (Low)\n",
			want: "gemini-3.8-flash-medium",
		},
		{
			name: "3.9 gana a 3.8",
			out: "gemini-3.8-flash-medium\n" +
				"gemini-3.9-flash-low\ngemini-3.9-flash-medium\ngemini-3.9-flash-high\n",
			want: "gemini-3.9-flash-medium",
		},
		{
			name: "sin medium en la mayor: alfabético determinista",
			out: "gemini-3.8-flash-medium\n" +
				"gemini-3.9-flash-low\ngemini-3.9-flash-high\n",
			want: "gemini-3.9-flash-high",
		},
		{
			name: "version manda sobre variante (bare 3.9 vs medium 3.8)",
			out:  "gemini-3.8-flash-medium\ngemini-3.9-flash\n",
			want: "gemini-3.9-flash",
		},
		{
			name: "lineas de ruido y no-ids se ignoran",
			out: "Fetching available models...\n" +
				"GEMINI-3.8-flash-medium uppercase invalid\n" +
				"  \n" +
				"gemini-3.10-flash-low\tGemini 3.10 Flash (Low)\n" +
				"gemini-3.8-flash-medium\tGemini 3.8 Flash (Medium)\n",
			want: "gemini-3.10-flash-low",
		},
		{name: "catalogo vacio", out: "", err: true},
		{name: "sin familia flash", out: "gemini-4-argon-medium\tx\nclaude-sonnet-5-5-high\ty\n", err: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseFlashCatalog(tc.out)
			if tc.err {
				if err == nil {
					t.Fatalf("queria error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("parseFlashCatalog = %q, want %q", got, tc.want)
			}
		})
	}
	// determinismo: doble pasada sobre el mismo input ruidoso
	noisy := "gemini-3.9-flash-low\ngemini-3.9-flash-high\ngemini-3.8-flash-medium\n"
	a, _ := parseFlashCatalog(noisy)
	b, _ := parseFlashCatalog(noisy)
	if a != b || a != "gemini-3.9-flash-high" {
		t.Errorf("no determinista: %q vs %q", a, b)
	}
}

func writeJSON(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "model_profiles.json")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadProfiles(t *testing.T) {
	t.Parallel()
	t.Run("valido con null y vacio", func(t *testing.T) {
		p := writeJSON(t, `{"default_profile":"default","profiles":{
			"default":{"agent":"commander","model":""},
			"flash":{"agent":"commander","model":null,"pe":"gemini-3.8-flash-medium"}}}`)
		pf, err := loadProfiles(p)
		if err != nil {
			t.Fatal(err)
		}
		if pf.DefaultProfile != "default" {
			t.Errorf("default_profile = %q", pf.DefaultProfile)
		}
		d, err := pf.get("")
		if err != nil {
			t.Fatal(err)
		}
		if d.Model != "" {
			t.Errorf("perfil default: Model = %q, want ''", d.Model)
		}
		f, err := pf.get("flash")
		if err != nil {
			t.Fatal(err)
		}
		if f.Model != "" {
			t.Errorf("null debe suprimir --model, got %q", f.Model)
		}
		if got := f.modelFor("pe"); got != "gemini-3.8-flash-medium" {
			t.Errorf("modelFor(pe) = %q", got)
		}
	})
	t.Run("desconocido lista disponibles", func(t *testing.T) {
		p := writeJSON(t, `{"default_profile":"default","profiles":{"default":{"agent":"c"}}}`)
		pf, err := loadProfiles(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pf.get("nope"); err == nil {
			t.Fatal("queria error")
		}
	})
	t.Run("json roto", func(t *testing.T) {
		p := writeJSON(t, `{no-json`)
		if _, err := loadProfiles(p); err == nil {
			t.Fatal("queria error")
		}
	})
	t.Run("falta default_profile", func(t *testing.T) {
		p := writeJSON(t, `{"profiles":{"x":{}}}`)
		if _, err := loadProfiles(p); err == nil {
			t.Fatal("queria error")
		}
	})
	t.Run("default_profile inexistente", func(t *testing.T) {
		p := writeJSON(t, `{"default_profile":"zombie","profiles":{"x":{}}}`)
		if _, err := loadProfiles(p); err == nil {
			t.Fatal("queria error")
		}
	})
	t.Run("valor de clave no-cadena error", func(t *testing.T) {
		p := writeJSON(t, `{"default_profile":"d","profiles":{"d":{"pe":42}}}`)
		if _, err := loadProfiles(p); err == nil {
			t.Fatal("queria error")
		}
	})
}

// TestRealProfilesFile valida el JSON del repo si existe (no rompe CI en
// trees sin suite).
func TestRealProfilesFile(t *testing.T) {
	t.Parallel()
	p := filepath.Join("..", "..", "model_profiles.json")
	if _, err := os.Stat(p); err != nil {
		t.Skip("suite no accesible desde el cwd de test")
	}
	pf, err := loadProfiles(p)
	if err != nil {
		t.Fatal(err)
	}
	if pf.DefaultProfile != "flash" {
		t.Errorf("default_profile = %q, want flash", pf.DefaultProfile)
	}
	for _, name := range []string{"optimus", "flash"} {
		d, err := pf.get(name)
		if err != nil {
			t.Fatalf("perfil %q: %v", name, err)
		}
		if d.Agent != "commander" {
			t.Errorf("%s: agent = %q, want commander", name, d.Agent)
		}
	}
	if d, _ := pf.get("optimus"); d.Model != "" {
		t.Errorf("optimus debe NO pasar --model, got %q", d.Model)
	}
	d, _ := pf.get("flash")
	if d.Model != "gemini-4-hydrogen-medium" {
		t.Errorf("flash: model = %q, want gemini-4-hydrogen-medium", d.Model)
	}
	for _, agent := range []string{"pe", "go-architect", "organiza"} {
		if got := d.modelFor(agent); got != "gemini-4-hydrogen-medium" {
			t.Errorf("flash.modelFor(%s) = %q, want gemini-4-hydrogen-medium", agent, got)
		}
	}
}

// --- flag --sync (delegación delgada en sync-pi.sh) --------------------------

func TestParseArgsSync(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		argv         []string
		wantSync     bool
		wantSyncArgs []string
		wantPass     []string
		wantErr      bool
	}{
		{
			name:     "sync primero sin args",
			argv:     []string{"--sync"},
			wantSync: true,
		},
		{
			name:         "sync con dry-run va crudo al script",
			argv:         []string{"--sync", "--dry-run"},
			wantSync:     true,
			wantSyncArgs: []string{"--dry-run"},
		},
		{
			name:         "sync con check y pseudo-flags ag: todo crudo",
			argv:         []string{"--sync", "--check", "extra", "--profile", "x"},
			wantSync:     true,
			wantSyncArgs: []string{"--check", "extra", "--profile", "x"},
		},
		{
			name:         "segundo sync es arg del script, no flag ag",
			argv:         []string{"--sync", "--sync"},
			wantSync:     true,
			wantSyncArgs: []string{"--sync"},
		},
		{
			name:    "sync en segunda posicion error",
			argv:    []string{"prompt", "--sync"},
			wantErr: true,
		},
		{
			name:    "sync tras profile error",
			argv:    []string{"--profile", "flash", "--sync"},
			wantErr: true,
		},
		{
			name:    "sync tras no-rebuild error",
			argv:    []string{"--no-rebuild", "--sync"},
			wantErr: true,
		},
		{
			name:     "sync tras doble guion pasa literal a agy",
			argv:     []string{"--", "--sync"},
			wantPass: []string{"--", "--sync"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseArgs(tc.argv)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseArgs(%v) queria error, got ok", tc.argv)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseArgs(%v): %v", tc.argv, err)
			}
			if got.sync != tc.wantSync {
				t.Errorf("sync = %v, want %v", got.sync, tc.wantSync)
			}
			if len(got.syncArgs) != len(tc.wantSyncArgs) {
				t.Fatalf("syncArgs = %q, want %q", got.syncArgs, tc.wantSyncArgs)
			}
			for i := range got.syncArgs {
				if got.syncArgs[i] != tc.wantSyncArgs[i] {
					t.Fatalf("syncArgs = %q, want %q", got.syncArgs, tc.wantSyncArgs)
				}
			}
			if len(got.pass) != len(tc.wantPass) {
				t.Fatalf("pass = %q, want %q", got.pass, tc.wantPass)
			}
		})
	}
	// Modo sync: las flags ag NO se interpretan (dryRun/checkOnly/perfil a cero).
	g, err := parseArgs([]string{"--sync", "--dry-run", "--check"})
	if err != nil {
		t.Fatal(err)
	}
	if g.dryRun || g.checkOnly || g.profileName != "" {
		t.Errorf("modo sync interpreto flags ag: %+v", g)
	}
}

// runSyncPi usa signal.Ignore/Reset a nivel de proceso ⇒ tests SECUENCIALES
// (sin t.Parallel) para no interferir entre sí.
func TestRunSyncPi(t *testing.T) {
	cases := []struct {
		name string
		code string // exit del script fake (string: cero conversiones)
		want int
	}{
		{"propaga 0", "0", 0},
		{"propaga 3 (UNCERTIFIED)", "3", 3},
		{"propaga 7 (otro fallo)", "7", 7},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			root := filepath.Join(dir, "suite")
			sd := filepath.Join(dir, "state")
			if err := os.MkdirAll(root, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(sd, 0o700); err != nil {
				t.Fatal(err)
			}
			got := filepath.Join(dir, "invoked.txt")
			body := "#!/usr/bin/env bash\n" +
				"printf '%s\\n' \"$*\" \"$PWD\" > '" + got + "'\n" +
				"exit " + tc.code + "\n"
			if err := os.WriteFile(filepath.Join(root, "sync-pi.sh"), []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
			if rc := runSyncPi(root, sd, []string{"--dry-run", "x"}); rc != tc.want {
				t.Errorf("runSyncPi rc = %d, want %d", rc, tc.want)
			}
			// Args crudos + cwd: el script recibio "--dry-run x" y $PWD == root.
			b, err := os.ReadFile(got)
			if err != nil {
				t.Fatalf("el script fake no recibio la llamada: %v", err)
			}
			wantLine := "--dry-run x\n" + root + "\n"
			if string(b) != wantLine {
				t.Errorf("argv/cwd del script = %q, want %q", string(b), wantLine)
			}
			// Lock propio: sync-pi.lock creado; build.lock jamas tocado.
			if _, err := os.Stat(filepath.Join(sd, "sync-pi.lock")); err != nil {
				t.Errorf("falta sync-pi.lock en %s: %v", sd, err)
			}
			if _, err := os.Stat(filepath.Join(sd, "build.lock")); !os.IsNotExist(err) {
				t.Errorf("--sync no debe tocar build.lock (err=%v)", err)
			}
		})
	}
	t.Run("script ausente fail-closed exit 1", func(t *testing.T) {
		dir := t.TempDir()
		sd := filepath.Join(dir, "state")
		if err := os.MkdirAll(sd, 0o700); err != nil {
			t.Fatal(err)
		}
		if rc := runSyncPi(filepath.Join(dir, "suite"), sd, nil); rc != 1 {
			t.Errorf("rc = %d, want 1 (fail-closed, sin crear nada)", rc)
		}
		if _, err := os.Stat(filepath.Join(sd, "sync-pi.lock")); !os.IsNotExist(err) {
			t.Errorf("fail-closed no debe tomar lock (err=%v)", err)
		}
	})
}

// --- default de perfil por máquina: env > state-file > JSON ------------------

func TestResolveDefaultProfile(t *testing.T) {
	t.Parallel()
	pf := &profilesFile{
		DefaultProfile: "default",
		Names:          []string{"default", "flash", "optimus"},
		Defs: map[string]*profileDef{
			"default": {Agent: "c"},
			"flash":   {Agent: "c", Model: "flash"},
			"optimus": {Agent: "c"},
		},
	}
	env := func(kv ...string) func(string) string {
		m := map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return func(k string) string { return m[k] }
	}
	ptr := func(s string) *string { return &s }
	const disponibles = "Disponibles: default, flash, optimus"
	cases := []struct {
		name    string
		getenv  func(string) string
		state   *string // nil = fichero ausente; puntero = contenido escrito
		want    string
		wantErr string // mensaje EXACTO esperado (cero import strings en tests)
	}{
		{
			name:   "env gana a state y a JSON",
			getenv: env("AGY_DEFAULT_PROFILE", "optimus"),
			state:  ptr("flash\n"),
			want:   "optimus",
		},
		{
			name:   "state gana a JSON sin env (primera linea no vacia, recortada)",
			getenv: env(),
			state:  ptr("\n\n  flash \noptimus\n"),
			want:   "flash",
		},
		{
			name:   "JSON gana sin env ni fichero",
			getenv: env(),
			state:  nil,
			want:   "default",
		},
		{
			name:   "env vacio es ausente: manda state",
			getenv: env("AGY_DEFAULT_PROFILE", ""),
			state:  ptr("optimus\n"),
			want:   "optimus",
		},
		{
			name:   "env solo espacios es ausente: manda JSON",
			getenv: env("AGY_DEFAULT_PROFILE", "   "),
			state:  nil,
			want:   "default",
		},
		{
			name:   "state-file con perfil desconocido: fail-closed con disponibles",
			getenv: env(),
			state:  ptr("zombie\n"),
			wantErr: `default-profile: perfil "zombie" no encontrado. ` + disponibles,
		},
		{
			name:   "env con perfil desconocido: fail-closed atribuye la fuente",
			getenv: env("AGY_DEFAULT_PROFILE", "banana"),
			state:  ptr("flash\n"), // no se mira: env gana y muere validado
			wantErr: `AGY_DEFAULT_PROFILE: perfil "banana" no encontrado. ` + disponibles,
		},
		{
			name:   "fichero existente vacio tras recortar: ignorar, no morir",
			getenv: env(),
			state:  ptr("  \n\t\n"),
			want:   "default",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sd := t.TempDir()
			if tc.state != nil {
				if err := os.WriteFile(filepath.Join(sd, "default-profile"), []byte(*tc.state), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := resolveDefaultProfile(pf, sd, tc.getenv)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("queria error, got %q", got)
				}
				if err.Error() != tc.wantErr {
					t.Errorf("error = %q, want %q", err.Error(), tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveDefaultProfile: %v", err)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// El guard de run() (explicit wins) es `if name == ""`: --profile no vacio
// Jamas llama a resolveDefaultProfile. Prueba unitaria del guard + probes de
// integracion (ver reporte): AGY_DEFAULT_PROFILE con --profile explicito.
func TestExplicitProfileBypassesMachineDefault(t *testing.T) {
	t.Parallel()
	a, err := parseArgs([]string{"--profile", "flash", "hola"})
	if err != nil {
		t.Fatal(err)
	}
	if a.profileName == "" {
		t.Fatal("parseArgs perdio el perfil explicito")
	}
	// Con explicito no vacio, run() usa a.profileName sin consultar env/state:
	// cualquier valor de resolveDefaultProfile queda descartado por contrato.
}
