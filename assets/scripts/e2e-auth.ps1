# Run from the repository root against a loopback instance with registration enabled.
param(
    [uri]$BaseUri = 'http://127.0.0.1:8080',
    [string]$Origin = 'http://localhost:3000'
)

$ErrorActionPreference = 'Stop'
if (!$BaseUri.IsLoopback -or $BaseUri.Scheme -notin 'http','https' -or $BaseUri.AbsolutePath -ne '/' -or $BaseUri.Query -or $BaseUri.Fragment) {
    throw 'Use an HTTP(S) loopback origin for this test.'
}

Add-Type -AssemblyName System.Net.Http
$jar = New-Object System.Net.CookieContainer
$handler = New-Object System.Net.Http.HttpClientHandler
$handler.UseCookies = $false
$handler.AllowAutoRedirect = $false
$handler.UseProxy = $false
$client = [System.Net.Http.HttpClient]::new($handler)
$client.Timeout = [TimeSpan]::FromSeconds(8)
$prefix = '/api/v1/auth/'

function Hex([byte[]]$bytes) {
    return [BitConverter]::ToString($bytes).Replace('-', '').ToLowerInvariant()
}

function Sha256Hex([byte[]]$bytes) {
    $hash = [System.Security.Cryptography.SHA256]::Create()
    try { return Hex ($hash.ComputeHash($bytes)) } finally { $hash.Dispose() }
}

function Invoke-AuthStep([string]$Method, [string]$Name, [int]$Status = 200, [int]$Code = 0, [string]$Json = '', $Credentials = $null) {
    $target = $prefix + $Name
    $request = [System.Net.Http.HttpRequestMessage]::new([System.Net.Http.HttpMethod]::new($Method), [uri]::new($BaseUri,$target))
    try {
        if ($Method -eq 'POST') {
            $request.Content = [System.Net.Http.ByteArrayContent]::new([Text.Encoding]::UTF8.GetBytes($Json))
            $request.Content.Headers.ContentType = [System.Net.Http.Headers.MediaTypeHeaderValue]::new('application/json')
            if ($Name -in 'refresh','logout') {
                [void]$request.Headers.TryAddWithoutValidation('Origin', $Origin)
                [void]$request.Headers.TryAddWithoutValidation('X-Requested-With', 'XMLHttpRequest')
            }
        }
        if ($null -ne $Credentials) {
            $access = [string]$Credentials.access_token
            $encoded = ([string]$Credentials.signing_key).Replace('-','+').Replace('_','/')
            $key = [Convert]::FromBase64String($encoded + '=')
            if (!$access -or $key.Length -ne 32) { throw 'Credential response is incomplete.' }
            $timestamp = [DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds().ToString([Globalization.CultureInfo]::InvariantCulture)
            $nonce = [Guid]::NewGuid().ToString('N')
            $bodyHash = Sha256Hex ([byte[]]@())
            $accessHash = Sha256Hex ([Text.Encoding]::UTF8.GetBytes($access))
            $signed = @('GM-HMAC-V1', $Method, $target, '', $bodyHash, $accessHash, $timestamp, $nonce) -join "`n"
            $mac = [System.Security.Cryptography.HMACSHA256]::new($key)
            try { $signature = Hex ($mac.ComputeHash([Text.Encoding]::UTF8.GetBytes($signed))) } finally { $mac.Dispose() }
            $request.Headers.Authorization = [System.Net.Http.Headers.AuthenticationHeaderValue]::new('Bearer',$access)
            [void]$request.Headers.TryAddWithoutValidation('X-Nonce',$nonce)
            [void]$request.Headers.TryAddWithoutValidation('X-Timestamp',$timestamp)
            [void]$request.Headers.TryAddWithoutValidation('X-Signature',$signature)
        }
        $cookieHeader = $jar.GetCookieHeader($request.RequestUri)
        if ($cookieHeader) { [void]$request.Headers.TryAddWithoutValidation('Cookie', $cookieHeader) }
        $response = $client.SendAsync($request).GetAwaiter().GetResult()
        try {
            if ($response.Headers.Contains('Set-Cookie')) {
                foreach ($value in $response.Headers.GetValues('Set-Cookie')) {
                    # .NET Framework rejects a sibling Path relative to the login URL.
                    $path = [regex]::Match($value, '(?i);\s*Path=([^;]+)').Groups[1].Value
                    if ($path -notin '/', ($prefix+'refresh') -or $value -match '(?i);\s*Domain=') { throw 'Unexpected credential path or domain.' }
                    $jar.SetCookies([uri]::new($BaseUri,$path), $value)
                }
            }
            $text = $response.Content.ReadAsStringAsync().GetAwaiter().GetResult()
            try { $payload = ConvertFrom-Json -InputObject $text } catch { throw "$Name did not return a valid JSON envelope." }
            if ([int]$response.StatusCode -ne $Status -or $null -eq $payload.code -or $payload.code -ne $Code) {
                throw "$Name did not return expected HTTP $Status / code $Code (observed HTTP $([int]$response.StatusCode))."
            }
            if (!$response.Headers.Contains('X-Request-ID') -or !$response.Headers.CacheControl.NoStore) { throw "$Name lacks response metadata." }
            if ($null -ne $payload.PSObject.Properties['refresh_token']) { throw "$Name exposed a refresh token in the response body." }
            Write-Host "$Name HTTP $Status code $Code"
            return $payload
        } finally { $response.Dispose() }
    } finally { $request.Dispose() }
}

try {
    $username = 'e2e_' + [Guid]::NewGuid().ToString('N').Substring(0,20)
    $password = [Guid]::NewGuid().ToString('N')
    $json = @{username=$username; password=$password} | ConvertTo-Json -Compress
    $refreshUri = [uri]::new($BaseUri,$prefix+'refresh')
    $meUri = [uri]::new($BaseUri,$prefix+'me')
    $null = Invoke-AuthStep POST register -Json $json
    if ($jar.GetCookies($refreshUri).Count -ne 0) { throw 'Registration issued cookies.' }
    $login = Invoke-AuthStep POST login -Json $json
    $old = @($jar.GetCookies($refreshUri) | Where-Object { $_.Path -eq $prefix+'refresh' })
    if ($old.Count -ne 1 -or !$old[0].HttpOnly -or $jar.GetCookies($meUri).Count -ne 1) { throw 'Unexpected credential path scope.' }
    $oldValue = $old[0].Value
    $me = Invoke-AuthStep GET me -Credentials $login
    if ($me.username -ne $username) { throw 'Current user does not match the login.' }
    $refresh = Invoke-AuthStep POST refresh
    $updated = @($jar.GetCookies($refreshUri) | Where-Object { $_.Path -eq $prefix+'refresh' })
    if ($updated.Count -ne 1 -or $oldValue -eq $updated[0].Value -or $login.signing_key -ne $refresh.signing_key) { throw 'Refresh rotation contract failed.' }
    $null = Invoke-AuthStep GET me -Credentials $refresh
    $null = Invoke-AuthStep POST logout
    if ($jar.GetCookies($refreshUri).Count -ne 0) { throw 'Logout did not expire both credentials.' }
    $null = Invoke-AuthStep GET me 401 1201 -Credentials $refresh
    Write-Host 'E2E PASS'
} finally { $client.Dispose() }
