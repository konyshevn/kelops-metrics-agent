#!/bin/sh
# kelops: type=counter unit=count interval=60s title="Orders created"
# A counter that only grows: Kelops shows it as a rate (orders per minute).
psql -At -c "select count(*) from orders"
