#!/bin/sh
# API container startup: apply pending migrations, seed the demo account and the
# public status monitors, then run the command (default `api serve`) as PID 1.
set -eu

if ! api migrate; then
	echo "api migrate failed (see the error above)." >&2
	echo "Only if it reports existing tables (a local database created by the former Prisma/NestJS API)," >&2
	echo "reset the local volume with 'make clean' (deletes local data); otherwise fix the cause and restart." >&2
	exit 1
fi
api seed
exec "$@"
