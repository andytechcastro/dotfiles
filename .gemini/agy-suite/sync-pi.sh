#!/usr/bin/env bash
# sync-pi.sh — sync the agy-port to homesrv (the Pi): preflight -> remote backup -> rsync
# sources (mirror layout) -> remote build/sync/verify -> cross-compiled ag binary -> report.
#
# Sister pipeline of build.sh / sync.sh / verify.sh (same fail-closed style). The Pi runs
# its OWN build.sh because build.sh bakes absolute $HOME paths into gate.sh at build time
# (spec C3: the laptop dist/ is NOT a legitimate remote input). Mirror layout is MANDATORY:
#   $PI_DEST/GEMINI.md  +  $PI_DEST/agy-suite/   (remote sync.sh resolves ../GEMINI.md —
#   break the mirror and every `ag` on the Pi dies at boot: build+sync unconditional + fail-closed).
#
# Usage:
#   ./sync-pi.sh              # full pipeline (7 steps)
#   ./sync-pi.sh --dry-run    # steps 1-2 real read-only + rsync -n + show-plan 3/5/6. ZERO writes.
#   ./sync-pi.sh --check      # remote verify.sh only + version certification. exit 0/3/verify-rc.
#
# Env: PI_HOST (homesrv) · PI_DEST (default remote $HOME/agy, validated under HOME)
#      PI_MIN_FREE_KB (153600) · PI_BACKUP_KEEP (5) · AGY_CERTIFIED_VERSION (1.5.17)
#
# Exit: 0 CERTIFIED-PASS · 1 pipeline failure (fail-closed) · 3 UNCERTIFIED (sync+verify OK
#       pero agy remoto ∉ tabla re-test README — verify.sh hardcodea «confirmed active on agy
#       1.5.17»; eso NO es certificación real en la Pi, no se propaga como PASS).
set -euo pipefail
export LC_ALL=C
unset CDPATH

cd "$(dirname "${BASH_SOURCE[0]}")"

PI_HOST="${PI_HOST:-homesrv}"
PI_MIN_FREE_KB="${PI_MIN_FREE_KB:-153600}"
PI_BACKUP_KEEP="${PI_BACKUP_KEEP:-5}"
AGY_CERTIFIED_VERSION="${AGY_CERTIFIED_VERSION:-1.5.17}"
DRY_RUN=0
CHECK_ONLY=0
PI_DEST_SET="${PI_DEST:-}"

log() { printf '[pi-sync] %s\n' "$*"; }
die() { printf '[pi-sync] FAIL: %s\n' "$*" >&2; exit 1; }

pi_path_unsafe() {
  # SEC-07 (copiado de bin/oc): any char that would break the single-quoted remote
  # argument strings. Spaces are allowed on purpose (legal in a HOME; every remote use
  # is single-quoted). Backslash matched as escaped pattern char.
  local v="$1"
  case "$v" in
    *"'"*|*'"'*|*'$'*|*'`'*|*';'*|*'|'*|*'&'*|*\\*|*$'\n'*) return 0 ;;
  esac
  return 1
}

# --- args ---------------------------------------------------------------------------
while [ $# -gt 0 ]; do
  case "$1" in
    --dry-run) DRY_RUN=1 ;;
    --check)   CHECK_ONLY=1 ;;
    *) die "unknown flag: $1 (usage: sync-pi.sh [--dry-run|--check])" ;;
  esac
  shift
done
{ [ "$DRY_RUN" != 1 ] || [ "$CHECK_ONLY" != 1 ]; } || die "--dry-run y --check son excluyentes"

# --- step 1: preflight local (read-only) ---------------------------------------------
command -v ssh >/dev/null 2>&1 || die "ssh not found locally"
command -v rsync >/dev/null 2>&1 || die "rsync not found locally"
command -v scp >/dev/null 2>&1 || die "scp not found locally"
[ -f "../GEMINI.md" ] || die "../GEMINI.md missing — mirror-layout source"
[ -d "suite" ] && [ -d "bin/ag" ] || die "suite/ o bin/ag missing — run from the agy-suite checkout"

log "1/7 preflight local: ssh ${PI_HOST} (BatchMode)"
ssh -n -o BatchMode=yes -o ConnectTimeout=10 "$PI_HOST" true \
  || die "ssh ${PI_HOST} no responde (BatchMode) — revisa host/keys/ssh_config antes de tocar nada"

# SEC-07 (defense in depth): el HOME lo responde el peer — attacker-influenceable aunque
# el ssh parezca de confianza. Se valida ANTES de Interpolarlo en comandos remotos.
RHOME=$(ssh -n "$PI_HOST" 'echo "$HOME"') || die "no remote HOME from ${PI_HOST}"
[ -n "$RHOME" ] || die "remote HOME empty on ${PI_HOST}"
case "$RHOME" in
  /*) ;;
  *) die "Refusing remote HOME from ${PI_HOST}: '${RHOME}' is not an absolute path." ;;
esac
case "$RHOME" in
  "/"|"/home"|"/root")
    die "Refusing implausible remote HOME from ${PI_HOST}: '${RHOME}' would make remote backup/delete targets catastrophic." ;;
esac
pi_path_unsafe "$RHOME" \
  && die "Refusing remote HOME from ${PI_HOST}: quotes or shell metacharacters would break remote quoting."

PI_DEST="${PI_DEST_SET:-$RHOME/agy}"
case "$PI_DEST" in
  /*) ;;
  *) die "PI_DEST must be absolute, got: ${PI_DEST}" ;;
esac
pi_path_unsafe "$PI_DEST" && die "PI_DEST contains quotes/metacharacters: ${PI_DEST}"
[ "$PI_DEST" = "$RHOME" ] && die "PI_DEST equals remote HOME — refusing (--delete anchor)"
case "$PI_DEST" in
  "$RHOME"/*) ;;
  *) die "PI_DEST must live under remote HOME (${RHOME}), got: ${PI_DEST}" ;;
esac
log "1/7 OK: ${PI_HOST} vivo · HOME=${RHOME} · DEST=${PI_DEST}"

# --- step 2: preflight remoto (deps + espacio, read-only) -----------------------------
log "2/7 preflight remoto: deps + df -k \$HOME"
AVAIL=$(ssh "$PI_HOST" bash -s <<'PRE'
set -eu
for d in bash rsync sha256sum awk tar df; do
  command -v "$d" >/dev/null 2>&1 \
    || { echo "[pi-sync] FAIL: dependency missing on peer: $d" >&2; exit 1; }
done
command -v python3 >/dev/null 2>&1 || command -v node >/dev/null 2>&1 \
  || { echo "[pi-sync] FAIL: neither python3 nor node on peer (verify.sh JSON parser)" >&2; exit 1; }
df -kP "$HOME" | awk 'NR==2 {print $4}'
PRE
) || die "preflight remoto de deps falló"
case "$AVAIL" in
  ''|*[!0-9]*) die "no pude leer espacio libre en \$HOME de ${PI_HOST}: '${AVAIL}'" ;;
esac
[ "$AVAIL" -ge "$PI_MIN_FREE_KB" ] \
  || die "espacio insuficiente en el Pi: ${AVAIL} KB < PI_MIN_FREE_KB=${PI_MIN_FREE_KB} KB (SD)"
log "2/7 OK: deps presentes · ${AVAIL} KB libres en \$HOME"

# --- --check: solo verify remoto + certificación de versión -----------------------------
certify() {
  # $1=verify rc -> imprime línea RESULT y sale con el código correspondiente.
  local rc="$1" ver
  [ "$rc" -eq 0 ] || { printf '[pi-sync] RESULT: FAIL (verify remoto rc=%s)\n' "$rc" >&2; exit "$rc"; }
  ver=$(ssh -n "$PI_HOST" "bash -lc 'agy --version 2>/dev/null'" \
        | grep -Eo '[0-9]+\.[0-9]+\.[0-9]+' | head -1) || true
  if [ "${ver:-}" = "$AGY_CERTIFIED_VERSION" ]; then
    printf '[pi-sync] RESULT: CERTIFIED-PASS (agy %s == tabla re-test README, verify rc=0)\n' "$ver"
    exit 0
  fi
  printf '[pi-sync] RESULT: UNCERTIFIED (agy %s ∉ tabla re-test README — verify.sh hardcodea 1.5.17; corre probe.sh interactivo en el Pi para certificar)\n' "${ver:-desconocida}"
  exit 3
}

if [ "$CHECK_ONLY" = 1 ]; then
  log "--check: solo verify remoto vía bash -lc"
  rc=0
  ssh -n "$PI_HOST" "bash -lc \"cd '$PI_DEST/agy-suite' && ./verify.sh\"" || rc=$?
  certify "$rc"
fi

# --- step 3: backup remoto (root EXCLUSIVO agy-sync, gate de forma) ----------------------
TS=$(date -u +%Y%m%dT%H%M%SZ)
BACKUP_REL="backups/agy-sync/agy-sync-$TS.tar.gz"
if [ "$DRY_RUN" = 1 ]; then
  log "3/7 DRY-RUN plan: tar.gz de ~/.gemini/{GEMINI.md,config/plugins,config/agents} -> ~/$BACKUP_REL + .sha256 + chmod go-rwx; prune mantiene $PI_BACKUP_KEEP (solo forma agy-sync-*, NUNCA ~/backups/oc-sync)"
  ssh -n "$PI_HOST" bash -s <<'PLAN' || true
for rel in .gemini/GEMINI.md .gemini/config/plugins .gemini/config/agents; do
  [ -e "$HOME/$rel" ] && echo "[pi-sync]   existiría en backup: $rel"
done
ls -1t "$HOME/backups/agy-sync"/agy-sync-*.tar.gz 2>/dev/null | head -3 \
  | sed 's|^|[pi-sync]   backups actuales: |'
PLAN
else
  log "3/7 backup remoto -> ~/$BACKUP_REL"
  # shellcheck disable=SC2087  # heredoc SIN comillas a propósito: $TS/$PI_BACKUP_KEEP expanden
  # en el cliente (los \$ remotos van escapados); patrón idéntico a bin/oc cmd_sync.
  ssh "$PI_HOST" bash -s <<EOF || die "backup remoto falló — aborta antes de cualquier escritura"
set -eu
ROOT="\$HOME/backups/agy-sync"
# gate de forma: este root es EXCLUSIVO del pipeline agy (lifecycle separado de oc-sync)
case "\$ROOT" in */backups/agy-sync) ;; *) echo "[pi-sync] FAIL: backup root shape" >&2; exit 1 ;; esac
mkdir -p "\$ROOT"; chmod go-rwx "\$ROOT"
ITEMS=""
for rel in .gemini/GEMINI.md .gemini/config/plugins .gemini/config/agents; do
  [ -e "\$HOME/\$rel" ] && ITEMS="\$ITEMS \$rel"
done
if [ -z "\$ITEMS" ]; then
  echo "[pi-sync] WARN: nada que respaldar en el Pi (~/.gemini vacío) — backup omitido"
  exit 0
fi
ARCH="\$ROOT/agy-sync-$TS.tar.gz"
tar -C "\$HOME" -czf "\$ARCH" -- \$ITEMS
tar -tzf "\$ARCH" >/dev/null || { echo "[pi-sync] FAIL: backup corrupto (tar -tzf)" >&2; exit 1; }
sha256sum "\$ARCH" > "\$ARCH.sha256"
chmod go-rwx "\$ARCH" "\$ARCH.sha256"
# prune: SOLO ficheros de forma agy-sync-* dentro de este root exclusivo
cd "\$ROOT"
ls -1t agy-sync-*.tar.gz 2>/dev/null | tail -n +$((PI_BACKUP_KEEP + 1)) | while IFS= read -r old; do
  rm -f -- "\$old" "\$old.sha256"
done
echo "[pi-sync] 3/7 OK: \$ARCH (\$(wc -c < "\$ARCH") B) + sidecar, go-rwx, keep=$PI_BACKUP_KEEP"
EOF
fi

# --- step 4: rsync de FUENTES con layout espejo -------------------------------------------
# Exclusiones: outputs de build locales + binario + tests. --delete-excluded purga además
# los restos de esas rutas en el destino (p.ej. un dist/ viejo de intentos previos).
RSYNC=(-az --delete --delete-excluded -v
       --exclude 'dist/' --exclude 'dist.stage/' --exclude 'dotagents/'
       --exclude 'bin/ag/ag' --exclude 'bin/ag/ag-arm64.tmp' --exclude '*.test')
[ "$DRY_RUN" = 1 ] || ssh -n "$PI_HOST" "mkdir -p '$PI_DEST/agy-suite'" \
  || die "no pude crear '$PI_DEST/agy-suite' en ${PI_HOST}"
log "4/7 rsync fuentes -> ${PI_HOST}:$PI_DEST/ (layout espejo: GEMINI.md + agy-suite/)"
if [ "$DRY_RUN" = 1 ]; then
  if ssh -n "$PI_HOST" "test -d '$PI_DEST/agy-suite'"; then
    rsync "${RSYNC[@]}" -n ./ "$PI_HOST:$PI_DEST/agy-suite/" || die "rsync -n suite falló"
  else
    log "4/7 DRY-RUN: ${PI_DEST}/agy-suite NO existe en el Pi — rsync live lo crearía (plan omitido)"
  fi
  if ssh -n "$PI_HOST" "test -d '$PI_DEST'"; then
    rsync -azn -v "../GEMINI.md" "$PI_HOST:$PI_DEST/GEMINI.md" || die "rsync -n GEMINI.md falló"
  else
    log "4/7 DRY-RUN: ${PI_DEST} NO existe en el Pi — live lo crearía con mkdir -p (plan omitido)"
  fi
else
  rsync "${RSYNC[@]}" ./ "$PI_HOST:$PI_DEST/agy-suite/" || die "rsync suite falló"
  rsync -az -v "../GEMINI.md" "$PI_HOST:$PI_DEST/GEMINI.md" || die "rsync GEMINI.md falló"
  log "4/7 OK"
fi

# --- step 5: remoto build + sync + verify (bash -lc, && fail-closed) ------------------------
# agy vive en ~/.local/bin/agy y el PATH no-interactivo NO lo incluye => SIEMPRE bash -lc.
if [ "$DRY_RUN" = 1 ]; then
  log "5/7 DRY-RUN plan: ssh ${PI_HOST} bash -lc 'cd $PI_DEST/agy-suite && ./build.sh && ./sync.sh && ./verify.sh'"
else
  log "5/7 remoto: build.sh && sync.sh && verify.sh (el build corre EN la Pi — gate.sh hornea \$HOME)"
  rc=0
  ssh -n "$PI_HOST" "bash -lc \"cd '$PI_DEST/agy-suite' && ./build.sh && ./sync.sh && ./verify.sh\"" || rc=$?
  [ "$rc" -eq 0 ] || die "pipeline remoto falló (rc=$rc) — nada instalado/certificado, abort fail-closed"
  log "5/7 OK: verify remoto rc=0 (ojo: su PASS «1.5.17» es hardcoded — step 7 decide certificación)"
fi

# --- step 6: cross-compile LOCAL del `ag` + deploy tmp+mv (ETXTBSY) ---------------------------
if [ "$DRY_RUN" = 1 ]; then
  log "6/7 DRY-RUN plan: cd bin/ag && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o ag-arm64.tmp; scp a mktemp remoto; mv a $PI_DEST/agy-suite/bin/ag/ag; ln -s ~/.local/bin/ag (si libre); echo optimus > ~/.local/share/agy-port/default-profile"
else
  command -v go >/dev/null 2>&1 || die "go not found locally — required for the arm64 cross-compile"
  log "6/7 cross-compile ag linux/arm64 (build local, cero go en la Pi)"
  rm -f "bin/ag/ag-arm64.tmp"
  ( cd bin/ag && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o ag-arm64.tmp . ) \
    || die "cross-compile falló"
  RTMP=$(ssh -n "$PI_HOST" 'mktemp /tmp/ag-arm64.XXXXXX') || die "mktemp remoto falló"
  scp -q "bin/ag/ag-arm64.tmp" "$PI_HOST:$RTMP" || { rm -f "bin/ag/ag-arm64.tmp"; die "scp falló"; }
  # shellcheck disable=SC2087  # ídem: $RTMP/$PI_DEST expanden en el cliente por diseño.
  ssh "$PI_HOST" bash -s <<EOF || die "deploy del binario falló"
set -eu
DEST='$PI_DEST/agy-suite/bin/ag'
mkdir -p "\$DEST"
mv '$RTMP' "\$DEST/ag"   # rename, no write-in-place: evita ETXTBSY si ag está ejecutando
chmod 755 "\$DEST/ag"
# binario REAL bajo el suite = linaje resolveSuite() de ag (sin sidecar fuera del layout)
LINK="\$HOME/.local/bin/ag"
if [ -e "\$LINK" ] || [ -L "\$LINK" ]; then
  cur=\$(readlink -f "\$LINK" 2>/dev/null || true)
  want=\$(readlink -f "\$DEST/ag")
  if [ "\$cur" = "\$want" ]; then
    echo "[pi-sync] 6/7 symlink ya correcto: \$LINK -> \$cur"
  else
    echo "[pi-sync] WARN: \$LINK existe y apunta a otra parte (\${cur:-no-resuelve}) — symlink OMITIDO"
  fi
else
  mkdir -p "\$HOME/.local/bin"
  ln -s "\$DEST/ag" "\$LINK"
  echo "[pi-sync] 6/7 symlink creado: \$LINK -> \$DEST/ag"
fi
rm -f '$RTMP' 2>/dev/null || true
# default-profile por maquina: el Pi arranca en optimus (override del default_profile
# del JSON, shared; leelo resolveDefaultProfile de ag via state file XDG). Idempotente.
mkdir -p "\$HOME/.local/share/agy-port"
echo 'optimus' > "\$HOME/.local/share/agy-port/default-profile"
echo "[pi-sync] 6/7 state file escrito: ~/.local/share/agy-port/default-profile = optimus"
EOF
  rm -f "bin/ag/ag-arm64.tmp"
  log "6/7 OK: binario arm64 en $PI_DEST/agy-suite/bin/ag/ag"
fi

# --- step 7: resumen + línea de certificación -------------------------------------------------
log "resumen: destino ${PI_HOST}:${PI_DEST} · backup ~/$BACKUP_REL · certificada=${AGY_CERTIFIED_VERSION} · dry-run=${DRY_RUN}"
rc=0
if [ "$DRY_RUN" = 1 ]; then
  log "DRY-RUN completo: ninguna escritura remota ejecutada (pasos 3/5/6 show-plan, paso 4 rsync -n)"
  exit 0
fi
certify "$rc"
