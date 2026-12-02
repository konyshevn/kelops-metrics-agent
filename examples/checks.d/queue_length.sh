#!/bin/sh
# kelops: type=gauge unit=count interval=30s title="Queue length"
# Prints one number: how many items are in the jobs list in Redis.
redis-cli llen jobs
