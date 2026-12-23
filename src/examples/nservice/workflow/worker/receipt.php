<?php
// Minimal, self-contained example of the existing Nelvi NAR Worker protocol.
$job = json_decode(trim(fgets(STDIN)), true);
$reference = $job['input']['reference'] ?? null;
if (!is_string($reference) || !preg_match('/^[a-zA-Z0-9_-]{1,40}$/', $reference)) {
    echo json_encode(['protocol' => 'nelvi.worker/1', 'type' => 'result', 'error' => [
        'code' => 'INVALID_REFERENCE', 'message' => 'invalid reference', 'retryable' => false
    ]]) . "\n";
    exit(0);
}
echo json_encode(['protocol' => 'nelvi.worker/1', 'type' => 'progress',
    'progress' => ['percent' => 100, 'phase' => 'complete', 'message' => 'receipt created']]) . "\n";
echo json_encode(['protocol' => 'nelvi.worker/1', 'type' => 'result',
    'result' => ['reference' => $reference, 'status' => 'processed']]) . "\n";
