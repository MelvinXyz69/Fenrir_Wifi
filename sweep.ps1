# Scan the local Wi-Fi subnet 192.168.1.0/24 and list devices that answer.
$subnet = "192.168.1."
$tasks = @()
$pings = @()
for ($i = 1; $i -le 254; $i++) {
    $p = New-Object System.Net.NetworkInformation.Ping
    $ip = "$subnet$i"
    $pings += $p
    $tasks += $p.SendPingAsync($ip, 300)
}
[System.Threading.Tasks.Task]::WaitAll($tasks, 15000) | Out-Null

Start-Sleep -Milliseconds 500
Write-Output "=== Devices that answered ping ==="
for ($i = 1; $i -le 254; $i++) {
    $t = $tasks[$i - 1]
    if ($t.IsCompleted -and $t.Result -and $t.Result.Status -eq "Success") {
        Write-Output "$subnet$i"
    }
}

Write-Output ""
Write-Output "=== Neighbor table on Wi-Fi interface (192.168.1.x) ==="
Get-NetNeighbor -AddressFamily IPv4 |
    Where-Object { $_.IPAddress -like "192.168.1.*" -and $_.State -ne "Unreachable" -and $_.LinkLayerAddress -ne "" -and $_.LinkLayerAddress -ne "00-00-00-00-00-00" } |
    Select-Object IPAddress, LinkLayerAddress, State |
    Sort-Object { [version]$_.IPAddress } |
    Format-Table -AutoSize
