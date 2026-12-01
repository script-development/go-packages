<?php

use Illuminate\Contracts\Http\Kernel;
use Illuminate\Support\Str;

require __DIR__.'/vendor/autoload.php';

@mkdir(__DIR__.'/bootstrap/cache', 0777, true);
@mkdir(__DIR__.'/storage/logs', 0777, true);

[, $trimFile, $datesFile] = $argv;

$trimmed = [];
$spaces = [];
for ($c = 0; $c <= 0x10FFFF; $c++) {
    if ($c >= 0xD800 && $c <= 0xDFFF) {
        continue;
    }
    $ch = mb_chr($c, 'UTF-8');
    if (Str::trim('a'.$ch) === 'a' && Str::trim($ch.'a') === 'a') {
        $trimmed[] = sprintf('%04X', $c);
    }
    if (preg_match('/^\s$/u', $ch)) {
        $spaces[] = sprintf('%04X', $c);
    }
}
file_put_contents($trimFile, json_encode([
    'php' => PHP_VERSION,
    'pcre2' => explode(' ', PCRE_VERSION)[0],
    'trimmed' => $trimmed,
    'spaces' => $spaces,
], JSON_PRETTY_PRINT)."\n");

$app = require __DIR__.'/bootstrap/app.php';
$app->make(Kernel::class)->bootstrap();
$validator = validator([], []);
$timestamp = Closure::bind(fn ($value) => $this->getDateTimestamp($value), $validator, get_class($validator));

$table = json_decode(file_get_contents($datesFile), true, 512, JSON_THROW_ON_ERROR);
foreach ($table['rows'] as &$row) {
    try {
        $row['timestamp'] = $timestamp($row['value']);
    } catch (Throwable $e) {
        $row['timestamp'] = get_class($e);
    }
    $row['date'] = $validator->validateDate('value', $row['value']);
}
unset($row);
$flags = JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE | JSON_PRESERVE_ZERO_FRACTION | JSON_THROW_ON_ERROR;
$lines = array_map(fn ($row) => json_encode($row, $flags), $table['rows']);
file_put_contents($datesFile, '{"recorded_with":'.json_encode([
    'laravel/framework' => Composer\InstalledVersions::getPrettyVersion('laravel/framework'),
    'nesbot/carbon' => Composer\InstalledVersions::getPrettyVersion('nesbot/carbon'),
    'php' => PHP_VERSION,
], $flags).",\n\"rows\":[\n".implode(",\n", $lines)."\n]}\n");
