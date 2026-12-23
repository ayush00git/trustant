#!/bin/bash
cd "$(dirname "$0")"
if test -z "$1"
then ./ssh.sh -p sudo k3s kubectl -n openserverless get whiskuser
else ./ssh.sh -p sudo k3s kubectl -n openserverless delete whiskuser "$1"
fi
