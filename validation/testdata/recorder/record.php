<?php

use Illuminate\Contracts\Http\Kernel;
use Illuminate\Http\Request;

require __DIR__.'/vendor/autoload.php';

@mkdir(__DIR__.'/bootstrap/cache', 0777, true);
@mkdir(__DIR__.'/storage/logs', 0777, true);

$versions = [
    'laravel/framework' => Composer\InstalledVersions::getPrettyVersion('laravel/framework'),
    'nesbot/carbon' => Composer\InstalledVersions::getPrettyVersion('nesbot/carbon'),
    'brick/math' => Composer\InstalledVersions::getPrettyVersion('brick/math'),
    'symfony/http-foundation' => Composer\InstalledVersions::getPrettyVersion('symfony/http-foundation'),
    'egulias/email-validator' => Composer\InstalledVersions::getPrettyVersion('egulias/email-validator'),
    'doctrine/lexer' => Composer\InstalledVersions::getPrettyVersion('doctrine/lexer'),
    'icu' => INTL_ICU_VERSION,
    'php' => PHP_VERSION,
    'pcre2' => explode(' ', PCRE_VERSION)[0],
    'post_max_size' => ini_get('post_max_size'),
];

foreach (array_slice($argv, 1) as $file) {
    $fixture = json_decode(file_get_contents($file), true, 512, JSON_THROW_ON_ERROR);
    $fixture['recorded_with'] = $versions;

    foreach ($fixture['rows'] as &$row) {
        $body = match (true) {
            isset($row['body_base64']) => base64_decode($row['body_base64'], true),
            isset($row['body_parts']) => implode('', array_map(fn ($part) => str_repeat($part[0], $part[1]), $row['body_parts'])),
            default => $row['body'],
        };
        $server = ['HTTP_ACCEPT' => 'application/json', 'CONTENT_LENGTH' => (string) strlen($body)];
        if (($row['content_type'] ?? 'application/json') !== '') {
            $server['CONTENT_TYPE'] = $row['content_type'] ?? 'application/json';
        }

        $app = require __DIR__.'/bootstrap/app.php';
        $kernel = $app->make(Kernel::class);
        $request = Request::create($row['path'], 'POST', [], [], [], $server, $body);
        $response = $kernel->handle($request);
        $kernel->terminate($request, $response);

        $row['status'] = $response->getStatusCode();
        $row['response'] = $response->getContent();
    }
    unset($row);

    file_put_contents($file, json_encode($fixture, JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE | JSON_THROW_ON_ERROR)."\n");
}
