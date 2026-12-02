# kelops: unit=count interval=60s title="Queued jobs"
# Windows (PowerShell): prints one number.
(Get-ChildItem -Path "C:\Queue" -File).Count
