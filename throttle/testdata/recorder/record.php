<?php

use Illuminate\Contracts\Http\Kernel;
use Illuminate\Http\Request;
use Illuminate\Support\Carbon;

require __DIR__.'/vendor/autoload.php';

@mkdir(__DIR__.'/bootstrap/cache', 0777, true);
@mkdir(__DIR__.'/storage/logs', 0777, true);
@mkdir(__DIR__.'/storage/framework/cache/data', 0777, true);
foreach (['CACHE_STORE' => 'file', 'APP_DEBUG' => 'false'] as $name => $value) {
    putenv("$name=$value");
    $_ENV[$name] = $_SERVER[$name] = $value;
}

$versions = [
    'laravel/framework' => Composer\InstalledVersions::getPrettyVersion('laravel/framework'),
    'php' => PHP_VERSION,
    'cache_store' => 'file',
];
$kept = ['content-type', 'x-ratelimit-limit', 'x-ratelimit-remaining', 'retry-after', 'x-ratelimit-reset'];

foreach (array_slice($argv, 1) as $file) {
    $fixture = json_decode(file_get_contents($file), true, 512, JSON_THROW_ON_ERROR);
    $fixture['recorded_with'] = $versions;
    $start = Carbon::parse($fixture['start']);

    foreach ($fixture['sequences'] as &$sequence) {
        $app = require __DIR__.'/bootstrap/app.php';
        (new Illuminate\Filesystem\Filesystem)->cleanDirectory(__DIR__.'/storage/framework/cache/data');
        $kernel = $app->make(Kernel::class);
        foreach ($sequence['requests'] as &$row) {
            if ($app->resolved('auth')) {
                $app['auth']->forgetGuards();
            }
            Carbon::setTestNow($start->copy()->addMilliseconds($row['at_ms']));
            $server = ['REMOTE_ADDR' => $row['ip'], 'HTTP_ACCEPT' => 'application/json'];
            if (isset($row['user'])) {
                $server['HTTP_X_RECORDER_USER'] = (string) $row['user'];
            }
            $request = Request::create('/api'.$row['path'], 'GET', [], [], [], $server);
            $response = $kernel->handle($request);
            $kernel->terminate($request, $response);

            $headers = [];
            foreach ($kept as $name) {
                if ($response->headers->has($name)) {
                    $headers[$name] = $response->headers->get($name);
                }
            }
            $row['status'] = $response->getStatusCode();
            $row['headers'] = $headers;
            $row['body'] = $response->getContent();
        }
        unset($row);
    }
    unset($sequence);
    Carbon::setTestNow();

    file_put_contents($file, json_encode($fixture, JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE | JSON_THROW_ON_ERROR)."\n");
}
