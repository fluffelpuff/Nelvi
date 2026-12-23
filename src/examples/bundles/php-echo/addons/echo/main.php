<?php
declare(strict_types=1);

$line = fgets(STDIN);
if ($line === false) {
    fwrite(STDERR, "missing invocation\n");
    exit(2);
}
$request = json_decode(trim($line), true, 32, JSON_THROW_ON_ERROR);
if (($request['protocol'] ?? '') !== 'nelvi.addon/1' || ($request['type'] ?? '') !== 'invoke') {
    fwrite(STDERR, "invalid invocation\n");
    exit(3);
}
$message = (string)($request['input']['message'] ?? '');
$response = [
    'protocol' => 'nelvi.addon/1',
    'type' => 'result',
    'requestId' => (string)($request['requestId'] ?? ''),
    'result' => [
        'message' => $message,
        'runtime' => 'php'
    ]
];
echo json_encode($response, JSON_THROW_ON_ERROR), "\n";
