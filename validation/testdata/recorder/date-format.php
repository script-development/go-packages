<?php

use Illuminate\Contracts\Http\Kernel;

require __DIR__.'/vendor/autoload.php';

@mkdir(__DIR__.'/bootstrap/cache', 0777, true);
@mkdir(__DIR__.'/storage/logs', 0777, true);

[, $file] = $argv;

$app = require __DIR__.'/bootstrap/app.php';
$app->make(Kernel::class)->bootstrap();
$validator = validator([], []);
$verdict = fn ($value) => $validator->validateDateFormat('value', $value, ['Y-m-d']) ? '1' : '0';

$grid = '';
$passes = 0;
for ($y = 0; $y <= 9999; $y++) {
    for ($m = 0; $m <= 19; $m++) {
        for ($d = 0; $d <= 39; $d++) {
            $v = $verdict(sprintf('%04d-%02d-%02d', $y, $m, $d));
            $grid .= $v;
            $passes += (int) $v;
        }
    }
}

// The draws are texts of up to 13 bytes, half of them shaped as a date, from a generator the
// Go test repeats: x = (x * 1103515245 + 12345) mod 2^31, from x = 1.
$alphabet = "0123456789-+ .:/T\tZ";
$x = 1;
$next = function (int $n) use (&$x): int {
    $x = ($x * 1103515245 + 12345) & 0x7FFFFFFF;

    return ($x >> 8) % $n;
};
$draws = '';
$drawPasses = 0;
for ($i = 0; $i < 200000; $i++) {
    $s = '';
    if ($next(2) === 0) {
        for ($j = $next(14); $j > 0; $j--) {
            $s .= $alphabet[$next(strlen($alphabet))];
        }
    } else {
        $s = str_pad((string) $next(100000), 1 + $next(6), '0', STR_PAD_LEFT).'-'
            .str_pad((string) $next(14), 1 + $next(3), '0', STR_PAD_LEFT).'-'
            .str_pad((string) $next(33), 1 + $next(3), '0', STR_PAD_LEFT);
        if ($next(4) === 0) {
            $s = $alphabet[$next(strlen($alphabet))].$s;
        }
        if ($next(4) === 0) {
            $s .= $alphabet[$next(strlen($alphabet))];
        }
    }
    $v = $verdict($s);
    $draws .= $v;
    $drawPasses += (int) $v;
}

$table = json_decode(file_get_contents($file), true, 512, JSON_THROW_ON_ERROR);
foreach ($table['rows'] as &$row) {
    $row['passes'] = $verdict($row['value']) === '1';
}
unset($row);

file_put_contents($file, json_encode([
    'recorded_with' => [
        'laravel/framework' => Composer\InstalledVersions::getPrettyVersion('laravel/framework'),
        'php' => PHP_VERSION,
    ],
    'grid_sha256' => hash('sha256', $grid),
    'grid_passes' => $passes,
    'draws_sha256' => hash('sha256', $draws),
    'draws_passes' => $drawPasses,
    'rows' => $table['rows'],
], JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE | JSON_THROW_ON_ERROR)."\n");
