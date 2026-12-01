<?php

use Illuminate\Auth\GenericUser;
use Illuminate\Foundation\Application;
use Illuminate\Foundation\Configuration\Exceptions;
use Illuminate\Foundation\Configuration\Middleware;
use Illuminate\Http\Request;
use Illuminate\Support\Facades\Auth;

return Application::configure(basePath: dirname(__DIR__))
    ->withRouting(
        api: __DIR__.'/../routes/api.php',
    )
    ->withMiddleware(function (Middleware $middleware): void {})
    ->withExceptions(function (Exceptions $exceptions): void {
        $exceptions->shouldRenderJsonWhen(
            fn (Request $request) => $request->is('api/*') || $request->expectsJson(),
        );
    })
    ->booted(function (Application $app): void {
        // Stands in for the session guard: the row's user, when it has one, is the request's user.
        config(['auth.defaults.guard' => 'recorder', 'auth.guards.recorder' => ['driver' => 'recorder']]);
        Auth::viaRequest('recorder', function (Request $request) {
            $id = $request->header('X-Recorder-User');

            return $id === null ? null : new GenericUser(['id' => (int) $id]);
        });
    })->create();
