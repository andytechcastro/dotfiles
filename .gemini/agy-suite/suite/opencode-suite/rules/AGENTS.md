{{INCLUDE:rule-language}}

## Binarios verificados en esta máquina (medidos 2026-11-26, `command -v` + `--version`)

| Binario | Ruta | Versión |
|---|---|---|
| go | /usr/bin/go | go1.27.4 linux/amd64 |
| node | /usr/bin/node | v26.13.1 (TypeScript strip: `node --experimental-strip-types` — sin bun ni deno) |
| trivy | /usr/bin/trivy | 0.76.2 (DB de vulnerabilidades cargada) |
| kubectl | /usr/bin/kubectl | presente |
| agy | /usr/bin/agy | 1.5.17 (auth: la del propietario, no de agente) |
| plannotator | /home/andres/.local/bin/plannotator | presente (+ MCP `plannotator-inbox` activo) |

Herramientas de plataforma con ruta horneada: `/home/andres/Proyectos/dotfiles/.config/opencode/tool/`
(`hex_check.go`, `k8s-pod-doctor.ts`, `tofu-scan.ts`) — invocadas por los skills del plugin con
ruta absoluta.

## Presupuestos de prompt (medida en bytes planos tras el flatten de build.sh)

- Límites duros (enforcement en build): `agents/*.md` ≤ 24576 B/file; `rules/*.md` ≤ 6144 B/file.
- Límites nativos de Antigravity: `24,000 B` por fichero de rule (trunca por encima) y presupuesto
  agregado de `20,000` tokens para todas las rules activas.

## Seguridad de contenido

- Cero secretos, tokens o credenciales en rules y skills: nunca en este repo, nunca en `dist/`,
  nunca en la copia instalada bajo `~/.gemini/config/plugins/`.
- Este fichero NO define personas ni roles de comportamiento: eso vive en `agents/`. Aquí solo
  hechos máquina-wide compartidos por todos los agentes.
