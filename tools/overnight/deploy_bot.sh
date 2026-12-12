#!/bin/sh
exec /usr/bin/python3 -B "$(dirname "$0")/deploy_bot.py" "$@"
