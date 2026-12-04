<?php

use Illuminate\Contracts\Http\Kernel;
use Illuminate\Http\Request;

require __DIR__.'/vendor/autoload.php';

foreach (['bootstrap/cache', 'storage/logs', 'storage/framework/sessions', 'storage/framework/views'] as $dir) {
    @mkdir(__DIR__.'/'.$dir, 0777, true);
}
foreach (['APP_KEY' => 'base64:'.base64_encode(str_repeat('k', 32)), 'APP_ENV' => 'production', 'APP_DEBUG' => 'false', 'SESSION_DRIVER' => 'file', 'APP_URL' => 'http://app.example.test'] as $k => $v) {
    putenv("$k=$v");
    $_ENV[$k] = $_SERVER[$k] = $v;
}

$versions = [
    'laravel/framework' => Composer\InstalledVersions::getPrettyVersion('laravel/framework'),
    'symfony/http-foundation' => Composer\InstalledVersions::getPrettyVersion('symfony/http-foundation'),
    'php' => PHP_VERSION,
];

function send(string $method, string $uri, array $params, array $cookies, array $server, string $content): array
{
    $app = require __DIR__.'/bootstrap/app.php';
    $kernel = $app->make(Kernel::class);
    $request = Request::create($uri, $method, $params, $cookies, [], $server, $content);
    $response = $kernel->handle($request);
    $kernel->terminate($request, $response);
    $set = [];
    foreach ($response->headers->getCookies() as $c) {
        $set[$c->getName()] = $c;
    }

    return [$response, $set];
}

// A fresh session, as a browser's first visit makes one: its cookies as the browser would send them, its token, and the
// XSRF-TOKEN value a frontend would copy into X-XSRF-TOKEN.
function visit(): array
{
    [$response, $set] = send('GET', 'http://app.example.test/token', [], [], ['HTTP_ACCEPT' => 'application/json'], '');

    $session = $set[config('session.cookie')];

    return [
        'cookies' => [$session->getName() => $session->getValue()],
        'token' => json_decode($response->getContent(), true)['token'],
        'xsrf' => $set['XSRF-TOKEN']->getValue(),
    ];
}

foreach (array_slice($argv, 1) as $file) {
    $fixture = json_decode(file_get_contents($file), true, 512, JSON_THROW_ON_ERROR);
    $fixture['recorded_with'] = $versions;

    foreach ($fixture['rows'] as &$row) {
        if (array_key_exists('set_cookie', $row)) {
            [, $set] = send('GET', 'http://app.example.test/token', [], [], ['HTTP_ACCEPT' => 'application/json'], '');
            $row['set_cookie'] = array_map(
                fn ($c) => preg_replace(['/^([^=]*)=[^;]*/', '/; expires=[^;]*/'], ['$1={value}', '; expires={expires}'], (string) $c),
                ['session' => $set[config('session.cookie')], 'xsrf' => $set['XSRF-TOKEN']],
            );

            continue;
        }
        $mine = visit();
        $other = visit();
        $server = ['HTTP_ACCEPT' => $row['accept'] ?? 'application/json'];
        foreach ($row['headers'] ?? [] as $name => $header) {
            $server['HTTP_'.strtoupper(str_replace('-', '_', $name))] = str_replace(['{plain}', '{xsrf}'], [$mine['token'], $mine['xsrf']], $header);
        }
        $value = fn (string $carrier, string $kind) => match ($kind) {
            'right' => $carrier === 'X-XSRF-TOKEN' ? $mine['xsrf'] : $mine['token'],
            'wrong' => $carrier === 'X-XSRF-TOKEN' ? $other['xsrf'] : $other['token'],
            default => $kind,
        };
        $params = [];
        $query = [];
        $content = $row['body'] ?? '';
        if (isset($row['content_type'])) {
            $server['CONTENT_TYPE'] = $row['content_type'];
        }
        foreach ($row['tokens'] ?? [] as $carrier => $kind) {
            if ($carrier === '_token') {
                $params['_token'] = $value($carrier, $kind);
                $server['CONTENT_TYPE'] = 'application/x-www-form-urlencoded';
                $content = http_build_query($params);
            } elseif ($carrier === '?_token') {
                $query['_token'] = $value($carrier, $kind);
            } elseif ($carrier === 'json:_token') {
                $server['CONTENT_TYPE'] = 'application/json';
                $content = json_encode(['_token' => $value($carrier, $kind)]);
            } else {
                $server['HTTP_'.strtoupper(str_replace('-', '_', $carrier))] = $value($carrier, $kind);
            }
        }
        $cookies = ($row['session'] ?? true) ? $mine['cookies'] : [];
        if (isset($row['body'])) {
            $content = str_replace(['{right}', '{wrong}'], [$mine['token'], $other['token']], $content);
            if (($row['content_type'] ?? '') === 'application/x-www-form-urlencoded') {
                parse_str($content, $params);
            }
        }
        $uri = 'http://app.example.test/write';
        if (isset($row['query'])) {
            $uri .= '?'.str_replace(['{right}', '{wrong}'], [$mine['token'], $other['token']], $row['query']);
        } elseif ($query) {
            $uri .= '?'.http_build_query($query);
        }
        [$response, $set] = send($row['method'] ?? 'POST', $uri, $params, $cookies, $server, $content);

        $row['status'] = $response->getStatusCode();
        $row['response_type'] = $response->headers->get('Content-Type');
        $row['response'] = $response->getContent();
        $xsrf = $set['XSRF-TOKEN'] ?? null;
        $row['xsrf_cookie'] = $xsrf === null ? null : [
            'max_age' => $xsrf->getMaxAge(),
            'path' => $xsrf->getPath(),
            'domain' => $xsrf->getDomain(),
            'secure' => $xsrf->isSecure(),
            'http_only' => $xsrf->isHttpOnly(),
            'same_site' => $xsrf->getSameSite(),
            'partitioned' => $xsrf->isPartitioned(),
            'raw' => $xsrf->isRaw(),
        ];
    }
    unset($row);
    foreach ($fixture['rows'] as &$row) {
        if (!array_key_exists('set_cookie', $row)) {
            $row['headers'] = (object) ($row['headers'] ?? []);
        }
    }
    unset($row);

    file_put_contents($file, json_encode($fixture, JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE | JSON_THROW_ON_ERROR)."\n");
}
