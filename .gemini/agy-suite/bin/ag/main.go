// ag — launcher del port Antigravity CLI (equivalente a oc para opencode).
//
// Cada arranque: build.sh + sync.sh INCONDICIONALES bajo flock (ruling D2),
// luego syscall.Exec("agy") con --agent/--model inyectados según el perfil
// (capa única: la función agy() de ~/.zshrc fue borrada 2026-11-26).
// Fallo de build/sync = muerte con el exit code del script (ruling D1).
// Machine-scoped: linux/amd64 (ruling D3); sin cross-compile documentado.
//go:build unix

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const agVersion = "0.1.0"
const lockTimeout = 120 * time.Second

// modelsTimeout acota el catálogo vivo de `agy models` (medido ~1.6 s).
const modelsTimeout = 10 * time.Second

// agySubcommands espeja la tabla de la antigua agy() de ~/.zshrc (borrada
// 2026-11-26, agy-cmd-20261126). Si el primer argumento agy es un verbo, ag
// no inyecta nada: agy parsea el subcomando nativamente y las flags globales
// delante romperían o desviarían su semántica. -h/--help/--version NO están
// aquí: los consume ag (los del binario agy siguen accesibles vía `agy` o
// `ag models`).
var agySubcommands = map[string]bool{
	"acp": true, "agent": true, "agents": true, "changelog": true,
	"help": true, "install": true, "mcp": true, "mic-serve": true,
	"models": true, "plugin": true, "plugins": true, "remote-control": true,
	"update": true,
}

type parsedArgs struct {
	profileName string
	noRebuild   bool
	buildOnly   bool
	checkOnly   bool
	dryRun      bool
	help        bool
	version     bool
	sync        bool     // --sync en argv[0]: delega en sync-pi.sh y nada más
	syncArgs    []string // argv crudo tras --sync: va tal cual a sync-pi.sh
	pass        []string
	sawAgent    bool
	sawModel    bool
	agentVal    string // valor explícito de --agent, si lo hubo
}

// parseArgs escanea os.Args[1:] a mano: el paquete flag para en el primer
// no-flag y dejaría "--profile x" como prompt de agy (silencioso, inaceptable).
// Flags de ag: consumidas (no reenviadas). "--" termina el parseo y se reenvía
// literal a agy. Excepción --sync: solo válido como argv[0]; canibaliza el
// resto del argv (crudo para sync-pi.sh, cero semántica de ag) y en cualquier
// otra posición es error explícito, nunca un flag silencioso de agy.
func parseArgs(argv []string) (*parsedArgs, error) {
	a := &parsedArgs{pass: []string{}}
	if len(argv) > 0 && argv[0] == "--sync" {
		a.sync = true
		a.syncArgs = append([]string{}, argv[1:]...)
		return a, nil
	}
	for i := 0; i < len(argv); i++ {
		tok := argv[i]
		if tok == "--" {
			a.pass = append(a.pass, argv[i:]...)
			break
		}
		if tok == "--sync" {
			return nil, errors.New("--sync debe ser el primer argumento de ag: tras él todo el argv va crudo a sync-pi.sh; en otra posición se reenviaría a agy")
		}
		switch {
		case tok == "--profile":
			if i+1 >= len(argv) {
				return nil, errors.New("--profile necesita un nombre de perfil")
			}
			a.profileName = argv[i+1]
			i++
			continue
		case strings.HasPrefix(tok, "--profile="):
			a.profileName = strings.TrimPrefix(tok, "--profile=")
			continue
		case tok == "--no-rebuild":
			a.noRebuild = true
			continue
		case tok == "--build":
			a.buildOnly = true
			continue
		case tok == "--check":
			a.checkOnly = true
			continue
		case tok == "--dry-run":
			a.dryRun = true
			continue
		case tok == "-h", tok == "--help":
			a.help = true
			continue
		case tok == "--version":
			a.version = true
			continue
		case tok == "--agent":
			a.sawAgent = true
			a.pass = append(a.pass, tok)
			if i+1 < len(argv) {
				i++
				a.agentVal = argv[i]
				a.pass = append(a.pass, argv[i])
			}
			continue
		case strings.HasPrefix(tok, "--agent="):
			a.sawAgent = true
			a.agentVal = strings.TrimPrefix(tok, "--agent=")
			a.pass = append(a.pass, tok)
			continue
		case tok == "--model":
			a.sawModel = true
			a.pass = append(a.pass, tok)
			if i+1 < len(argv) {
				i++
				a.pass = append(a.pass, argv[i])
			}
			continue
		case strings.HasPrefix(tok, "--model="):
			a.sawModel = true
			a.pass = append(a.pass, tok)
			continue
		}
		// Flag desconocida de agy o posicional → passthrough.
		a.pass = append(a.pass, tok)
	}
	return a, nil
}

type profileDef struct {
	Agent  string
	Model  string
	Agents map[string]string
}

// modelFor: profile[agente] no vacío gana al model global; ""/null/ausente
// suprimen --model (B-8).
func (p *profileDef) modelFor(agent string) string {
	if v, ok := p.Agents[agent]; ok && v != "" {
		return v
	}
	return p.Model
}

type profilesFile struct {
	DefaultProfile string
	Names          []string
	Defs           map[string]*profileDef
}

func loadProfiles(path string) (*profilesFile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, fmt.Errorf("%s: JSON inválido: %w", path, err)
	}
	pf := &profilesFile{Defs: map[string]*profileDef{}}
	dv, ok := top["default_profile"]
	if !ok {
		return nil, fmt.Errorf(`%s: falta la clave "default_profile"`, path)
	}
	if err := json.Unmarshal(dv, &pf.DefaultProfile); err != nil || pf.DefaultProfile == "" {
		return nil, fmt.Errorf(`%s: "default_profile" debe ser una cadena no vacía`, path)
	}
	pv, ok := top["profiles"]
	if !ok {
		return nil, fmt.Errorf(`%s: falta la clave "profiles"`, path)
	}
	var profs map[string]json.RawMessage
	if err := json.Unmarshal(pv, &profs); err != nil {
		return nil, fmt.Errorf(`%s: "profiles" debe ser un objeto: %w`, path, err)
	}
	for name, body := range profs {
		var m map[string]any
		if err := json.Unmarshal(body, &m); err != nil {
			return nil, fmt.Errorf("%s: perfil %q: %w", path, name, err)
		}
		def := &profileDef{Agents: map[string]string{}}
		for k, v := range m {
			switch k {
			case "agent":
				s, ok := v.(string)
				if !ok {
					return nil, fmt.Errorf(`%s: perfil %q: "agent" debe ser cadena`, path, name)
				}
				def.Agent = s
			case "model":
				if v == nil {
					continue // null = no pasar --model (B-8)
				}
				s, ok := v.(string)
				if !ok {
					return nil, fmt.Errorf(`%s: perfil %q: "model" debe ser cadena o null`, path, name)
				}
				def.Model = s
			default:
				s, ok := v.(string)
				if !ok {
					return nil, fmt.Errorf("%s: perfil %q: clave de agente %q debe ser cadena", path, name, k)
				}
				def.Agents[k] = s
			}
		}
		pf.Defs[name] = def
		pf.Names = append(pf.Names, name)
	}
	sort.Strings(pf.Names)
	if _, ok := pf.Defs[pf.DefaultProfile]; !ok {
		return nil, fmt.Errorf("%s: default_profile %q no existe en \"profiles\" (disponibles: %s)",
			path, pf.DefaultProfile, strings.Join(pf.Names, ", "))
	}
	return pf, nil
}

func (f *profilesFile) get(name string) (*profileDef, error) {
	if name == "" {
		name = f.DefaultProfile
	}
	d, ok := f.Defs[name]
	if !ok {
		return nil, fmt.Errorf("perfil %q no encontrado. Disponibles: %s", name, strings.Join(f.Names, ", "))
	}
	return d, nil
}

// resolveDefaultProfile: perfil efectivo cuando el usuario NO pasa --profile
// (override por máquina). Precedencia fija, en este orden:
//
//	1. env AGY_DEFAULT_PROFILE no vacío (tras recortar) — escape hatch
//	2. <sd>/default-profile: primera línea no vacía tras recortar. Fichero
//	   ausente/ilegible ⇒ silencio; presente pero vacío tras recortar ⇒ se
//	   IGNORA (no muere).
//	3. default_profile del JSON (comportamiento histórico)
//
// Nombre inexistente en 1 o 2 ⇒ error fail-closed con la fuente atribuida y
// los disponibles (mismo estilo que --profile desconocido vía pf.get; no se
// cae al nivel 3 con un valor podrido). El --profile explícito del usuario
// gana a los 3 niveles y ni pasa por aquí. getenv inyectable para tests
// (os.Getenv en producción); el fichero se lee una sola vez.
func resolveDefaultProfile(pf *profilesFile, sd string, getenv func(string) string) (string, error) {
	if v := strings.TrimSpace(getenv("AGY_DEFAULT_PROFILE")); v != "" {
		if _, err := pf.get(v); err != nil {
			return "", fmt.Errorf("AGY_DEFAULT_PROFILE: %w", err)
		}
		return v, nil
	}
	if b, err := os.ReadFile(filepath.Join(sd, "default-profile")); err == nil {
		for _, ln := range strings.Split(string(b), "\n") {
			s := strings.TrimSpace(ln)
			if s == "" {
				continue
			}
			if _, err := pf.get(s); err != nil {
				return "", fmt.Errorf("%s: %w", "default-profile", err)
			}
			return s, nil
		}
	}
	return pf.DefaultProfile, nil
}

// buildArgv compone el argv final de agy (sin argv[0]). model es el valor
// EFECTIVO ya resuelto (keyword "flash" → id de catálogo vía resolveModelValue;
// "" ⇒ no inyectar --model). Subcomando o --model explícito del usuario ⇒
// cero inyección de modelo (la resolución ni se dispara en esos casos).
func buildArgv(a *parsedArgs, def *profileDef, model string) []string {
	out := make([]string, 0, len(a.pass)+4)
	if len(a.pass) > 0 && agySubcommands[a.pass[0]] {
		return append(out, a.pass...)
	}
	if !a.sawAgent && def.Agent != "" {
		out = append(out, "--agent", def.Agent)
	}
	if !a.sawModel && model != "" {
		out = append(out, "--model", model)
	}
	return append(out, a.pass...)
}

// --- keyword de tier "flash" (spec B', resuelta contra el catálogo vivo) -----
//
// Formato REAL de `agy models` (medido 2026-11-26, agy 1.5.17): una línea por
// modelo con forma TSV "<id>\t<display name>", p.ej.
// "gemini-3.8-flash-medium\tGemini 3.8 Flash (Medium)". La línea
// "Fetching available models..." va por STDERR y no contamina stdout.
// Coste medido: ~1.6 s por invocación ⇒ caché sidecar flash-resolved.txt
// keyed por la salida de `agy --version` (invalidación natural en upgrade).
var (
	validIDRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	flashFamRe = regexp.MustCompile(`^gemini-([0-9]+)\.([0-9]+)-flash(?:-(low|medium|high))?$`)
)

type modelValueKind int

const (
	mvNone modelValueKind = iota
	mvLiteral
	mvFlash
)

// classifyModelValue: ""/null/ausente → mvNone (no pasar --model). "flash" →
// mvFlash (resolver). Forma de id agy (minúsculas, charset de id, con "-") →
// mvLiteral (passthrough: los ids concretos siguen válidos). Cualquier otra
// cosa ⇒ keyword desconocida: error explícito, NUNCA se pasa --model banana
// a agy (fail-closed).
func classifyModelValue(v string) (modelValueKind, error) {
	switch v {
	case "":
		return mvNone, nil
	case "flash":
		return mvFlash, nil
	}
	if validIDRe.MatchString(v) && strings.Contains(v, "-") {
		return mvLiteral, nil
	}
	return mvNone, fmt.Errorf("unknown model keyword %q (supported: flash)", v)
}

// parseFlashCatalog es pura: recibe el stdout de `agy models` y devuelve el id
// elegido. Regla: MAYOR versión numérica x.y; dentro de esa versión, variante
// "medium" primero; fallback determinista = primera variante en orden
// alfabético. Cero candidatos ⇒ error.
func parseFlashCatalog(out string) (string, error) {
	type cand struct {
		id      string
		major   int
		minor   int
		variant string
	}
	better := func(c, b *cand) bool {
		if c.major != b.major {
			return c.major > b.major
		}
		if c.minor != b.minor {
			return c.minor > b.minor
		}
		if (c.variant == "medium") != (b.variant == "medium") {
			return c.variant == "medium"
		}
		return c.variant < b.variant
	}
	var best *cand
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		id := f[0]
		if !validIDRe.MatchString(id) {
			continue
		}
		m := flashFamRe.FindStringSubmatch(id)
		if m == nil {
			continue
		}
		major, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		minor, err := strconv.Atoi(m[2])
		if err != nil {
			continue
		}
		c := &cand{id: id, major: major, minor: minor, variant: m[3]}
		if best == nil || better(c, best) {
			best = c
		}
	}
	if best == nil {
		return "", errors.New("agy models: cero candidatos flash (familia gemini-N.N-flash-{low,medium,high} ausente del catálogo)")
	}
	return best.id, nil
}

// resolveFlash consulta caché o catálogo vivo. fromCache informa a --check.
func resolveFlash(sd, agyPath string) (id string, fromCache bool, err error) {
	ver := agyVersion(agyPath)
	cf := filepath.Join(sd, "flash-resolved.txt")
	if ver != "" {
		if b, rerr := os.ReadFile(cf); rerr == nil {
			cv, cid, ok := strings.Cut(strings.TrimSpace(string(b)), "\t")
			if ok && cv == ver && cid != "" {
				return cid, true, nil
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), modelsTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, agyPath, "models").Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", false, fmt.Errorf("agy models: timeout de %s", modelsTimeout)
		}
		return "", false, fmt.Errorf("agy models: %w", err)
	}
	id, err = parseFlashCatalog(string(out))
	if err != nil {
		return "", false, err
	}
	if ver != "" {
		_ = os.WriteFile(cf, []byte(ver+"\t"+id+"\n"), 0o600)
	}
	return id, false, nil
}

// resolveModelValue aplica classify + (si keyword) catálogo. Devuelve el id
// efectivo para --model ("" = no inyectar).
func resolveModelValue(sd, agyPath, v string) (string, error) {
	k, err := classifyModelValue(v)
	if err != nil {
		return "", err
	}
	switch k {
	case mvLiteral:
		return v, nil
	case mvFlash:
		id, _, err := resolveFlash(sd, agyPath)
		return id, err
	}
	return "", nil
}

func isSuiteDir(dir string) bool {
	for _, f := range []string{"build.sh", "sync.sh"} {
		if st, err := os.Stat(filepath.Join(dir, f)); err != nil || st.IsDir() {
			return false
		}
	}
	return true
}

func evalSymlinks(p string) string {
	for i := 0; i < 40; i++ {
		t, err := os.Readlink(p)
		if err != nil {
			return p
		}
		if !filepath.IsAbs(t) {
			t = filepath.Join(filepath.Dir(p), t)
		}
		p = t
	}
	return p
}

func ancestorHit(startDir string) string {
	dir := startDir
	for {
		if isSuiteDir(dir) {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func stateDir() (string, error) {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "share")
	}
	d := filepath.Join(base, "agy-port")
	return d, os.MkdirAll(d, 0o700)
}

// resolveSuite: AGY_SUITE_ROOT > linaje del ejecutable (symlink o instalado
// bajo el suite) > linaje del cwd > sidecar sembrado por una ejecución previa.
func resolveSuite() string {
	if v := os.Getenv("AGY_SUITE_ROOT"); v != "" {
		abs, err := filepath.Abs(evalSymlinks(v))
		if err != nil || !isSuiteDir(abs) {
			fatal("AGY_SUITE_ROOT=%q no es un agy-suite (faltan build.sh/sync.sh)", v)
		}
		return abs
	}
	if exe, err := os.Executable(); err == nil {
		if d := ancestorHit(filepath.Dir(evalSymlinks(exe))); d != "" {
			return d
		}
	}
	if wd, err := os.Getwd(); err == nil {
		if d := ancestorHit(wd); d != "" {
			return d
		}
	}
	if sd, err := stateDir(); err == nil {
		if b, err := os.ReadFile(filepath.Join(sd, "suite-root")); err == nil {
			p := strings.TrimSpace(string(b))
			if p != "" && isSuiteDir(p) {
				return p
			}
		}
	}
	fatal("no encuentro el agy-suite: define AGY_SUITE_ROOT o ejecuta ag una vez desde dentro del repo (la ruta queda sembrada en $XDG_STATE_HOME/agy-port/suite-root)")
	return ""
}

func seedSidecar(sd, root string) {
	_ = os.WriteFile(filepath.Join(sd, "suite-root"), []byte(root+"\n"), 0o600)
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "ag: "+format+"\n", args...)
	os.Exit(1)
}

func acquireLock(sd, name string, timeout time.Duration) *os.File {
	path := filepath.Join(sd, name)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		fatal("no puedo abrir %s: %v", path, err)
	}
	deadline := time.Now().Add(timeout)
	warned := false
	for {
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			return f
		}
		if !warned {
			fmt.Fprintf(os.Stderr, "ag: otro proceso tiene %s — esperando…\n", name)
			warned = true
		}
		if time.Now().After(deadline) {
			f.Close()
			fatal("timeout de lock %s (%s) — otro ag colgado; revisa: pgrep -a ag", name, timeout)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// syncLockTimeout: el sync a la Pi es preflight + backup + rsync + build
// REMOTO por ssh; los 120 s del build.lock local no cubren ventanas de red
// lentas ⇒ lock propio con 5 min.
const syncLockTimeout = 5 * time.Minute

// runSyncPi delega en <suite>/sync-pi.sh (pipeline del PE: port a homesrv).
// Cero build.sh/sync.sh local, cero perfiles, cero launch de agy: la ruta
// --sync termina aquí. Fail-closed si el script no existe (el flag puede ir
// por delante del merge del pipeline). El exit code del script se propaga TAL
// CUAL (0 OK · 3 UNCERTIFIED · otros = fallo).
func runSyncPi(root, sd string, args []string) int {
	script := filepath.Join(root, "sync-pi.sh")
	if st, err := os.Stat(script); err != nil || st.IsDir() {
		fmt.Fprintf(os.Stderr, "ag: sync-pi.sh no encontrado bajo %s (¿suite sin el pipeline del PE?)\n", root)
		return 1
	}
	lf := acquireLock(sd, "sync-pi.lock", syncLockTimeout)
	defer lf.Close()
	// Mismo patrón que runScript: ag sobrevive a la señal para propagar el
	// exit code del hijo (lock liberado limpio, status fiel para el caller).
	signal.Ignore(os.Interrupt, syscall.SIGTERM)
	defer signal.Reset(os.Interrupt, syscall.SIGTERM)
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Dir = root
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				fmt.Fprintln(os.Stderr, "ag: sync-pi.sh interrumpido por señal — sync remoto posiblemente incompleto")
			}
			return ee.ExitCode()
		}
		fmt.Fprintf(os.Stderr, "ag: no puedo ejecutar %s: %v\n", script, err)
		return 1
	}
	return 0
}

// runScript ejecuta un script del suite con stdio heredado. Durante la
// ventana de sync, SIGINT/SIGTERM quedan bloqueados en ag: el grupo recibe
// la señal y el script muere a medias, pero ag sobrevive lo justo para NO
// lanzar agy contra una instalación truncada (P6: hook roto = semántica
// agy desconocida).
func runScript(root, script string, extraEnv []string) int {
	signal.Ignore(os.Interrupt, syscall.SIGTERM)
	defer signal.Reset(os.Interrupt, syscall.SIGTERM)
	cmd := exec.Command("bash", script)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), extraEnv...)
	err := cmd.Run()
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			fmt.Fprintf(os.Stderr, "ag: %s interrumpido por señal — instalación posiblemente incompleta.\n"+
				"Corre manualmente: cd %s && ./build.sh && ./sync.sh\n", script, root)
		}
		return ee.ExitCode()
	}
	fmt.Fprintf(os.Stderr, "ag: no puedo ejecutar %s: %v\n", script, err)
	return 1
}

func agyVersion(agyPath string) string {
	out, err := exec.Command(agyPath, "--version").Output()
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(out))
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	return line
}

// checkAgyVersion implementa la congelación post-upgrade del README como
// WARN (ruling C.2-B): cambio de versión detectado vs state ⇒ aviso grande;
// siembra silenciosa la primera vez.
func checkAgyVersion(sd, agyPath string, dryRun bool) {
	cur := agyVersion(agyPath)
	if cur == "" {
		fmt.Fprintln(os.Stderr, "ag: WARN: `agy --version` no respondió — omito el control de upgrade")
		return
	}
	f := filepath.Join(sd, "agy-version")
	prevB, err := os.ReadFile(f)
	if err != nil {
		if !dryRun {
			_ = os.WriteFile(f, []byte(cur+"\n"), 0o600)
		}
		return
	}
	prev := strings.TrimSpace(string(prevB))
	if prev == cur {
		return
	}
	fmt.Fprintf(os.Stderr, `
!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!
ag: agy CAMBIÓ DE VERSIÓN: %s → %s
    RE-CERTIFICA antes de confiar en el gate (README §Re-test gate):
      cd <suite> && ./verify.sh && ./probe.sh   (requiere login del owner)
    Sync congelado hasta que 1-3 pasen — pero el auto-sync de ag NO
    respeta el freeze: considera no usar 'ag' hasta re-certificar.
!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!
`, prev, cur)
	if !dryRun {
		_ = os.WriteFile(f, []byte(cur+"\n"), 0o600)
	}
}

// zombieWarn (ruling D4): zombi = instalado en ~/.gemini/config/agents cuyo
// stem figure en el historial de stems producidos por el suite pero ya NO en
// dist. WARN-only, nunca borra. Los ajenos puros no se avisan (sync.sh ya
// los REPORTA y son legítimos).
func zombieWarn(root, sd string) {
	produced := map[string]bool{}
	for _, plugin := range []string{"opencode-suite", "opencode-personal"} {
		m, _ := filepath.Glob(filepath.Join(root, "dist", plugin, "agents", "*.md"))
		for _, p := range m {
			produced[strings.TrimSuffix(filepath.Base(p), ".md")] = true
		}
	}
	if len(produced) == 0 {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	installed, _ := filepath.Glob(filepath.Join(home, ".gemini", "config", "agents", "*.md"))
	f := filepath.Join(sd, "agent-stems")
	hist := map[string]bool{}
	if b, err := os.ReadFile(f); err == nil {
		for _, ln := range strings.Fields(string(b)) {
			hist[ln] = true
		}
	}
	var zombies []string
	for _, p := range installed {
		stem := strings.TrimSuffix(filepath.Base(p), ".md")
		if !produced[stem] && hist[stem] {
			zombies = append(zombies, stem)
		}
	}
	for s := range produced {
		hist[s] = true
	}
	sort.Strings(zombies)
	for _, stem := range zombies {
		fmt.Fprintf(os.Stderr, "ag: WARN: huérfano del port en ~/.gemini/config/agents: %s (sync.sh es aditivo, nunca borra) — si sobra: agy agent delete %s\n", stem, stem)
	}
	keys := make([]string, 0, len(hist))
	for s := range hist {
		keys = append(keys, s)
	}
	sort.Strings(keys)
	_ = os.WriteFile(f, []byte(strings.Join(keys, "\n")+"\n"), 0o600)
}

func doCheck(root, sd string, pf *profilesFile, agyPath string) {
	fmt.Printf("ag %s\n", agVersion)
	fmt.Printf("suite:    %s\n", root)
	manifest := filepath.Join(root, "dist", "manifest.sha256")
	if b, err := os.ReadFile(manifest); err == nil {
		fmt.Printf("manifest: %s — %d entradas\n", manifest, strings.Count(string(b), "\n"))
	} else {
		fmt.Printf("manifest: AUSENTE — ./build.sh lo creará (%v)\n", os.IsNotExist(err))
	}
	if ents, err := filepath.Glob(filepath.Join(root, "dist", "*")); err == nil {
		fmt.Printf("dist:     %d entradas bajo dist/\n", len(ents))
	}
	fmt.Printf("agy:      %s — %s\n", agyPath, agyVersion(agyPath))
	// keyword "flash" (spec B'): resolución actual (caché válida o catálogo vivo).
	if id, cached, err := resolveFlash(sd, agyPath); err != nil {
		fmt.Printf("flash:    ERROR — %v\n", err)
	} else {
		src := "agy models (refrescado)"
		if cached {
			src = "caché flash-resolved.txt"
		}
		fmt.Printf("flash:    flash → %s [%s]\n", id, src)
	}
	if sdir, err := stateDir(); err == nil {
		fmt.Printf("state:    %s\n", sdir)
	}
	fmt.Printf("perfiles: default=%s — %s\n", pf.DefaultProfile, strings.Join(pf.Names, ", "))
}

func usage(w io.Writer) {
	fmt.Fprintf(w, `ag %s — launcher del port agy (capa única; la función agy() de ~/.zshrc fue retirada)

USO
  ag [ag-flags] [agy-args...]        build.sh+sync.sh incondicionales + lanza agy
  ag --profile flash <prompt...>     con el modelo/defaults del perfil "flash"
  ag -- <args...>                    el -- termina el parseo de ag (literal a agy)
  ag --build                         solo build.sh + sync.sh, sin lanzar
  ag --check                         estado (suite/manifest/agy/perfiles), sin lanzar
  ag --dry-run [args]                sync con DRY_RUN=1 + imprime el argv agy final
  ag --sync [--dry-run|--check]      → sync-pi.sh (port a homesrv Pi); args van
                                     crudos al script, exit propagado (3=UNCERTIFIED)

FLAGS DE AG (consumidas, nunca reenviadas)
  --profile X  --no-rebuild  --build  --check  --dry-run  -h|--help  --version
  --sync       solo como primer arg; el resto del argv NO se parsea (es de sync-pi.sh)

INYECCIÓN (replica de la antigua agy() zsh)
  primer arg agy ∈ {acp|agent|agents|changelog|help|install|mcp|mic-serve|
                    models|plugin|plugins|remote-control|update} → CERO inyección
  --agent[/=] explícito      → no se inyecta agente
  --model[/=] explícito      → no se inyecta modelo
  perfil: model = profiles[<agente-usado>] si clave no vacía, si no, model
          global del perfil; ""/null/ausente ⇒ NO se pasa --model
  default sin --profile (por máquina): AGY_DEFAULT_PROFILE >
          $XDG_STATE_HOME/agy-port/default-profile (1ª línea no vacía) >
          default_profile del JSON; nombre unknown ⇒ fail-closed
  - el valor puede ser la KEYWORD "flash": se resuelve al id de MAYOR versión
    de la familia gemini-N.N-flash-* del catálogo vivo (agy models, medio
    preferido; caché keyed por agy --version). Keyword desconocida ⇒ error
    fail-closed; ids concretos ⇒ passthrough literal (siempre válidos).

INVARIANTES
  - linux/amd64 (machine-scoped); syscall.Exec/flock: no portable a windows.
  - build+sync SIEMPRE bajo flock %s/agy-port/build.lock (timeout %s).
  - build.sh/sync.sh fallan ⇒ ag muere con su exit code (no lanza con dist roto).
  - ctrl-c durante build/sync ⇒ ag NO lanza agy.
  - upgrade de agy detectado ⇒ WARN de re-certificación (README §Re-test gate).
  - zombis de agentes ⇒ WARN (nunca borra); hand-edits en ~/.gemini quedan
    reparados por el sync incondicional de cada arranque.

INSTALL
  cd <suite>/bin/ag && go build -o ~/.local/bin/ag .
  # resolución de raíz: $AGY_SUITE_ROOT > binario bajo el suite > cwd en el
  # repo > sidecar %s/agy-port/suite-root (se siembra en la primera ejecución
  # exitosa).
`, agVersion, "$XDG_STATE_HOME", lockTimeout, "$XDG_STATE_HOME")
}

func run() {
	a, err := parseArgs(os.Args[1:])
	if err != nil {
		fatal("%v", err)
	}
	if a.help {
		usage(os.Stdout)
		os.Exit(0)
	}
	if a.version {
		fmt.Printf("ag %s\n", agVersion)
		os.Exit(0)
	}
	root := resolveSuite()
	sd, err := stateDir()
	if err != nil {
		fatal("directorio de estado: %v", err)
	}
	seedSidecar(sd, root)

	// Ruta --sync: delegación pura en sync-pi.sh bajo su propio flock. No
	// carga perfiles, no busca agy, no toca build.sh/sync.sh locales.
	if a.sync {
		os.Exit(runSyncPi(root, sd, a.syncArgs))
	}

	agyPath, err := exec.LookPath("agy")
	if err != nil {
		fmt.Fprintln(os.Stderr, "ag: agy no encontrado en PATH (esperado: /usr/bin/agy)")
		os.Exit(127)
	}
	pf, err := loadProfiles(filepath.Join(root, "model_profiles.json"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "ag:", err)
		os.Exit(1)
	}
	if a.checkOnly {
		doCheck(root, sd, pf, agyPath)
		os.Exit(0)
	}
	checkAgyVersion(sd, agyPath, a.dryRun)

	if a.buildOnly || !a.noRebuild {
		lf := acquireLock(sd, "build.lock", lockTimeout)
		if a.dryRun {
			fmt.Fprintln(os.Stderr, "ag: dry-run: omito ./build.sh; sync con DRY_RUN=1 (plan visible, cero escrituras)")
			if rc := runScript(root, "./sync.sh", []string{"DRY_RUN=1"}); rc != 0 {
				lf.Close()
				fmt.Fprintf(os.Stderr, "ag: sync.sh (dry) falló (exit %d)\n", rc)
				os.Exit(rc)
			}
		} else {
			if rc := runScript(root, "./build.sh", nil); rc != 0 {
				lf.Close()
				fmt.Fprintf(os.Stderr, "ag: build.sh falló (exit %d) — NO lanzo agy (D1: dist/ sin validar)\n", rc)
				os.Exit(rc)
			}
			if rc := runScript(root, "./sync.sh", nil); rc != 0 {
				lf.Close()
				fmt.Fprintf(os.Stderr, "ag: sync.sh falló (exit %d) — NO lanzo agy (D1: instalación incompleta)\n", rc)
				os.Exit(rc)
			}
			zombieWarn(root, sd)
		}
		lf.Close()
	}
	if a.buildOnly {
		fmt.Fprintln(os.Stderr, "ag: build+sync OK")
		os.Exit(0)
	}
	// --profile explícito gana a la precedencia de máquina (env > state > JSON)
	// y no la consulta; la resolución (y su única lectura del fichero) ocurre
	// solo cuando el usuario no pidió perfil.
	name := a.profileName
	if name == "" {
		var rerr error
		if name, rerr = resolveDefaultProfile(pf, sd, os.Getenv); rerr != nil {
			fatal("%v", rerr)
		}
	}
	def, err := pf.get(name)
	if err != nil {
		fatal("%v", err)
	}
	// Resolución de keyword (spec B'): SOLO si el valor efectivo del perfil es
	// keyword y el usuario no pasó --model (su flag manda y jamás se resuelve);
	// subcomando agy ⇒ cero inyección ⇒ cero resolución.
	var effModel string
	isSub := len(a.pass) > 0 && agySubcommands[a.pass[0]]
	if !isSub && !a.sawModel {
		agent := a.agentVal
		if agent == "" {
			agent = def.Agent
		}
		if mv := def.modelFor(agent); mv != "" {
			effModel, err = resolveModelValue(sd, agyPath, mv)
			if err != nil {
				fatal("%v", err)
			}
		}
	}
	argv := buildArgv(a, def, effModel)
	if a.dryRun {
		fmt.Printf("agy %s\n", strings.Join(argv, " "))
		os.Exit(0)
	}
	if err := syscall.Exec(agyPath, append([]string{"agy"}, argv...), os.Environ()); err != nil {
		fatal("exec %s: %v", agyPath, err)
	}
}

func main() {
	run()
}
