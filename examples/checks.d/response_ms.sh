#!/bin/sh
# kelops: unit=ms interval=60s title="Site response time"
# Response time of the home page in milliseconds.
curl -s -o /dev/null -w '%{time_total}' https://example.com/ | awk '{ printf "%.0f\n", $1 * 1000 }'
