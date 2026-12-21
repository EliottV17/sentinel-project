#!/bin/sh
# API container startup: apply pending migrations, seed the demo account and the
# public status monitors, then run the command (default `api serve`) as PID 1.
set -eu

api migrate
api seed
exec "$@"
