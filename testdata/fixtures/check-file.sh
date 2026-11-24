#!/bin/sh
# Test fixture: health check that succeeds while the given file exists.
test -f "$1"
