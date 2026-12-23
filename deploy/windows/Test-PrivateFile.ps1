# Validate the effective ACL on a Windows secret-bearing configuration file.
# Fail closed if a broad principal has read/write access; do not print secrets.
param([Parameter(Mandatory=$true)][string]$Path)
$ErrorActionPreference = 'Stop'
try {
  $item = Get-Item -LiteralPath $Path -Force
  if ($item.PSIsContainer) { throw 'Expected a regular file' }
  if (($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) { throw 'Reparse points are not permitted' }
  $acl = Get-Acl -LiteralPath $Path
  $broad = @('S-1-1-0','S-1-5-11','S-1-5-32-545','S-1-5-32-546','S-1-5-7')
  foreach ($ace in $acl.GetAccessRules($true,$true,[System.Security.Principal.SecurityIdentifier])) {
    if ($ace.AccessControlType -ne [System.Security.AccessControl.AccessControlType]::Allow) { continue }
    if ($broad -contains $ace.IdentityReference.Value) {
      $rights = [System.Security.AccessControl.FileSystemRights]::Read -bor
                [System.Security.AccessControl.FileSystemRights]::Write -bor
                [System.Security.AccessControl.FileSystemRights]::Modify -bor
                [System.Security.AccessControl.FileSystemRights]::FullControl
      if (($ace.FileSystemRights -band $rights) -ne 0) {
        throw 'Broad Windows user group can access this private file'
      }
    }
  }
  exit 0
} catch {
  Write-Error "Private file ACL validation failed: $($_.Exception.Message)"
  exit 1
}
