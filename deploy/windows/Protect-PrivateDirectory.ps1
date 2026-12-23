# Remove inherited/broad Windows access BEFORE creating any secret files.
param([Parameter(Mandatory=$true)][string]$Path)
$ErrorActionPreference = 'Stop'
try {
  $item = Get-Item -LiteralPath $Path -Force
  if (-not $item.PSIsContainer) { throw 'Expected an existing directory' }
  if (($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) { throw 'Directory reparse points are prohibited' }
  $acl = Get-Acl -LiteralPath $Path
  $owner = $acl.GetOwner([System.Security.Principal.SecurityIdentifier])
  $acl.SetAccessRuleProtection($true,$false)
  foreach ($ace in @($acl.GetAccessRules($true,$false,[System.Security.Principal.SecurityIdentifier]))) {
    $acl.RemoveAccessRuleSpecific($ace) | Out-Null
  }
  $ids = @($owner.Value,'S-1-5-18','S-1-5-32-544') | Select-Object -Unique
  foreach ($id in $ids) {
    $sid = New-Object System.Security.Principal.SecurityIdentifier($id)
    $inherit = [System.Security.AccessControl.InheritanceFlags]::ContainerInherit -bor
               [System.Security.AccessControl.InheritanceFlags]::ObjectInherit
    $rule = [System.Security.AccessControl.FileSystemAccessRule]::new(
      $sid,[System.Security.AccessControl.FileSystemRights]::FullControl,
      $inherit,[System.Security.AccessControl.PropagationFlags]::None,
      [System.Security.AccessControl.AccessControlType]::Allow)
    $acl.AddAccessRule($rule)
  }
  Set-Acl -LiteralPath $Path -AclObject $acl
  exit 0
} catch {
  Write-Error "Cannot secure Nelvi Windows directory: $($_.Exception.Message)"
  exit 1
}
