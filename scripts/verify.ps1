param([switch]$Integration)
$ErrorActionPreference='Stop'
$taskRoot=Split-Path $PSScriptRoot -Parent
Push-Location $taskRoot
try {
 $goExe=if($env:ORDERSYS_GO){$env:ORDERSYS_GO}else{'D:\Go\bin\go.exe'}
 $gofmt=Join-Path (Split-Path $goExe -Parent) 'gofmt.exe'
 $files=Get-ChildItem cmd,internal,test -Filter '*.go' -Recurse | ForEach-Object FullName
 $unformatted=& $gofmt -l $files
 if($LASTEXITCODE -ne 0 -or $unformatted){throw 'Go formatting check failed'}
 foreach($argsList in @(@('mod','verify'),@('test','./...'),@('vet','./...'),@('build','-o','bin/','./cmd/...'))){
  & "$PSScriptRoot/go.ps1" @argsList
  if($LASTEXITCODE -ne 0){throw "Go check failed: $argsList"}
 }
 & "$PSScriptRoot/go.ps1" test -run TestWireFixtures -v ./internal/shared/event | Out-File -Encoding utf8 .cache/fnd003-wire.txt
 if($LASTEXITCODE -ne 0){throw 'Wire fixture generation failed'}
 python scripts/check_contracts.py .cache/fnd003-wire.txt
 if($LASTEXITCODE -ne 0){throw 'Contract validation failed'}
 python scripts/check_seckill_contracts.py
 if($LASTEXITCODE -ne 0){throw 'Seckill contract checks failed'}
 python scripts/check_point_contracts.py
 if($LASTEXITCODE -ne 0){throw 'Point contract checks failed'}
 python scripts/check_trade_contracts.py
 if($LASTEXITCODE -ne 0){throw 'Trade contract checks failed'}
 python scripts/check_infra_config.py
 if($LASTEXITCODE -ne 0){throw 'Infrastructure configuration validation failed'}
 & "$PSScriptRoot/test-race.ps1"
 if($LASTEXITCODE -ne 0){throw 'Race checks failed'}
 if($Integration){
  $userFixtures=Join-Path $taskRoot '.cache/bas002-user-wire.json'
  $previousUserFixtures=$env:ORDERSYS_USER_FIXTURES
  $previousAddressFixtures=$env:ORDERSYS_ADDRESS_FIXTURES
  $env:ORDERSYS_ADDRESS_FIXTURES=Join-Path $taskRoot '.cache/bas003-wire.json'
  $previousSeckillOrderFixtures=$env:ORDERSYS_SECKILL_ORDER_FIXTURES
  $env:ORDERSYS_SECKILL_ORDER_FIXTURES=Join-Path $taskRoot '.cache/sec007-wire.json'
  $previousAdmissionFixtures=$env:ORDERSYS_ADMISSION_FIXTURES
  $env:ORDERSYS_ADMISSION_FIXTURES=Join-Path $taskRoot '.cache/sec004-wire.json'
  $previousActivityFixtures=$env:ORDERSYS_ACTIVITY_FIXTURES
  $env:ORDERSYS_ACTIVITY_FIXTURES=Join-Path $taskRoot '.cache/sec002-wire.json'
  $previousRefundFixtures=$env:ORDERSYS_REFUND_FIXTURES
  $env:ORDERSYS_REFUND_FIXTURES=Join-Path $taskRoot '.cache/trd007-wire.json'
  $previousCloseFixtures=$env:ORDERSYS_CLOSE_FIXTURES
  $env:ORDERSYS_CLOSE_FIXTURES=Join-Path $taskRoot '.cache/trd006-wire.json'
  $previousCallbackFixtures=$env:ORDERSYS_CALLBACK_FIXTURES
  $env:ORDERSYS_CALLBACK_FIXTURES=Join-Path $taskRoot '.cache/trd005-wire.json'
  $previousPaymentFixtures=$env:ORDERSYS_PAYMENT_FIXTURES
  $env:ORDERSYS_PAYMENT_FIXTURES=Join-Path $taskRoot '.cache/trd004-wire.json'
  $previousOrderFixtures=$env:ORDERSYS_ORDER_FIXTURES
  $env:ORDERSYS_ORDER_FIXTURES=Join-Path $taskRoot '.cache/trd003-wire.json'
  $previousInventoryFixtures=$env:ORDERSYS_INVENTORY_FIXTURES
  $env:ORDERSYS_INVENTORY_FIXTURES=Join-Path $taskRoot '.cache/trd002-wire.json'
  $previousCartFixtures=$env:ORDERSYS_CART_FIXTURES
  $env:ORDERSYS_CART_FIXTURES=Join-Path $taskRoot '.cache/bas006-wire.json'
  $previousProductFixtures=$env:ORDERSYS_PRODUCT_FIXTURES
  $env:ORDERSYS_PRODUCT_FIXTURES=Join-Path $taskRoot '.cache/bas005-wire.json'
  $previousAdminFixtures=$env:ORDERSYS_ADMIN_FIXTURES
  $env:ORDERSYS_ADMIN_FIXTURES=Join-Path $taskRoot ".cache/bas004-wire.json"
  $env:ORDERSYS_USER_FIXTURES=$userFixtures
  try {
  & "$PSScriptRoot/go.ps1" test -tags integration -count=1 -v ./test/integration
  if($LASTEXITCODE -ne 0){throw 'Real integration checks failed'}
  python scripts/check_seckill_contracts.py $env:ORDERSYS_ACTIVITY_FIXTURES $env:ORDERSYS_ADMISSION_FIXTURES $env:ORDERSYS_SECKILL_ORDER_FIXTURES
  if($LASTEXITCODE -ne 0){throw 'Activity contract checks failed'}
  python scripts/check_user_contracts.py $userFixtures $env:ORDERSYS_ADDRESS_FIXTURES
  if($LASTEXITCODE -ne 0){throw 'User HTTP contract checks failed'}
  python scripts/check_admin_contracts.py $env:ORDERSYS_ADMIN_FIXTURES
  if($LASTEXITCODE -ne 0){throw "Admin contract checks failed"}
  python scripts/check_product_contracts.py $env:ORDERSYS_PRODUCT_FIXTURES
  if($LASTEXITCODE -ne 0){throw 'Product contract checks failed'}
  python scripts/check_cart_contracts.py $env:ORDERSYS_CART_FIXTURES
  if($LASTEXITCODE -ne 0){throw 'Cart contract checks failed'}
  python scripts/check_inventory_contracts.py $env:ORDERSYS_INVENTORY_FIXTURES
  if($LASTEXITCODE -ne 0){throw 'Inventory contract checks failed'}
  python scripts/check_order_contracts.py $env:ORDERSYS_ORDER_FIXTURES
  if($LASTEXITCODE -ne 0){throw 'Order contract checks failed'}
  python scripts/check_payment_contracts.py $env:ORDERSYS_PAYMENT_FIXTURES
  if($LASTEXITCODE -ne 0){throw 'Payment contract checks failed'}
  python scripts/check_callback_contracts.py $env:ORDERSYS_CALLBACK_FIXTURES
  if($LASTEXITCODE -ne 0){throw 'Payment callback checks failed'}
  python scripts/check_close_contracts.py $env:ORDERSYS_CLOSE_FIXTURES
  if($LASTEXITCODE -ne 0){throw 'Close contract checks failed'}
  python scripts/check_refund_contracts.py $env:ORDERSYS_REFUND_FIXTURES
  if($LASTEXITCODE -ne 0){throw 'Refund contract checks failed'}
  } finally { $env:ORDERSYS_SECKILL_ORDER_FIXTURES=$previousSeckillOrderFixtures; $env:ORDERSYS_ADMISSION_FIXTURES=$previousAdmissionFixtures; $env:ORDERSYS_ACTIVITY_FIXTURES=$previousActivityFixtures; $env:ORDERSYS_REFUND_FIXTURES=$previousRefundFixtures; $env:ORDERSYS_CLOSE_FIXTURES=$previousCloseFixtures; $env:ORDERSYS_CALLBACK_FIXTURES=$previousCallbackFixtures; $env:ORDERSYS_PAYMENT_FIXTURES=$previousPaymentFixtures; $env:ORDERSYS_ORDER_FIXTURES=$previousOrderFixtures; $env:ORDERSYS_INVENTORY_FIXTURES=$previousInventoryFixtures; $env:ORDERSYS_CART_FIXTURES=$previousCartFixtures; $env:ORDERSYS_PRODUCT_FIXTURES=$previousProductFixtures; $env:ORDERSYS_ADDRESS_FIXTURES=$previousAddressFixtures; $env:ORDERSYS_USER_FIXTURES=$previousUserFixtures; $env:ORDERSYS_ADMIN_FIXTURES=$previousAdminFixtures }
 }else{Write-Output 'Integration not requested; this run is NOT full FND-003 acceptance.'}
}finally{Pop-Location}
