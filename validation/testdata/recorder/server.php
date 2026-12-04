<?php

use Illuminate\Contracts\Http\Kernel;
use Illuminate\Http\Request;

require __DIR__.'/vendor/autoload.php';

if ($_SERVER['REQUEST_URI'] === '/recorded-with') {
    echo json_encode([
        'laravel/framework' => Composer\InstalledVersions::getPrettyVersion('laravel/framework'),
        'nesbot/carbon' => Composer\InstalledVersions::getPrettyVersion('nesbot/carbon'),
        'brick/math' => Composer\InstalledVersions::getPrettyVersion('brick/math'),
        'symfony/http-foundation' => Composer\InstalledVersions::getPrettyVersion('symfony/http-foundation'),
        'egulias/email-validator' => Composer\InstalledVersions::getPrettyVersion('egulias/email-validator'),
        'doctrine/lexer' => Composer\InstalledVersions::getPrettyVersion('doctrine/lexer'),
        'icu' => INTL_ICU_VERSION,
        'php' => PHP_VERSION,
        'pcre2' => explode(' ', PCRE_VERSION)[0],
        ...array_combine($limits = [
            'post_max_size', 'max_input_vars', 'max_input_nesting_level', 'upload_max_filesize',
            'max_file_uploads', 'max_multipart_body_parts', 'display_errors', 'arg_separator.input',
        ], array_map('ini_get', $limits)),
    ]);

    return;
}

@mkdir(__DIR__.'/bootstrap/cache', 0777, true);
@mkdir(__DIR__.'/storage/logs', 0777, true);

$app = require __DIR__.'/bootstrap/app.php';
$kernel = $app->make(Kernel::class);
$request = Request::capture();
$response = $kernel->handle($request);
$response->send();
$kernel->terminate($request, $response);
