#!/bin/sh
# Regenerates ch0*.tex from ../0*.md (diagrams are hand-written TikZ in diagrams/).
set -e
cd "$(dirname "$0")"
conv() { DIAGRAMS="$2" pandoc "../$1" -f markdown-implicit_figures+lists_without_preceding_blankline -t latex --columns=60 --top-level-division=chapter --lua-filter=md2tex.lua -o "$3"; }
conv 01-requisitos.md "" ch01.tex
conv 02-herramientas.md "" ch02.tex
conv 03-flujos.md "f0-arranque,f1-invocacion,f2-paper,f3-negociacion,f4-transferencia,f5-compuesta,f6-estado,f7-oidc" ch03.tex
conv 04-diseno.md "d-arquitectura" ch04.tex
conv 05-validacion.md "" ch05.tex
