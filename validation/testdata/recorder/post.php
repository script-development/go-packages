<?php

[, $base] = $argv;

$send = function (string $method, string $path, ?string $contentType, string $body) use ($base): array {
    $headers = ['Accept: application/json', 'Expect:'];
    if ($contentType !== null) {
        $headers[] = 'Content-Type: '.$contentType;
    }
    $curl = curl_init($base.$path);
    curl_setopt_array($curl, [
        CURLOPT_CUSTOMREQUEST => $method,
        CURLOPT_POSTFIELDS => $body,
        CURLOPT_HTTPHEADER => $headers,
        CURLOPT_RETURNTRANSFER => true,
    ]);
    $response = curl_exec($curl);
    if ($response === false) {
        throw new RuntimeException(curl_error($curl));
    }

    return [curl_getinfo($curl, CURLINFO_RESPONSE_CODE), $response];
};

$versions = json_decode($send('GET', '/recorded-with', null, '')[1], true, 512, JSON_THROW_ON_ERROR);

foreach (array_slice($argv, 2) as $file) {
    $fixture = json_decode(file_get_contents($file), true, 512, JSON_THROW_ON_ERROR);
    $fixture['recorded_with'] = $versions;

    foreach ($fixture['rows'] as &$row) {
        $body = match (true) {
            isset($row['body_base64']) => base64_decode($row['body_base64'], true),
            isset($row['body_parts']) => implode('', array_map(fn ($part) => str_repeat($part[0], $part[1]), $row['body_parts'])),
            default => $row['body'],
        };
        [$row['status'], $row['response']] = $send($row['method'] ?? 'POST', $row['path'], $row['content_type'] ?? null, $body);
        if (isset($row['twin'])) {
            [$row['twin_status'], $row['twin_response']] = $send('POST', $row['path'], 'application/json', $row['twin']);
        }
    }
    unset($row);

    file_put_contents($file, json_encode($fixture, JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE | JSON_THROW_ON_ERROR)."\n");
}
