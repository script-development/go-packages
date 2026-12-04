<?php

namespace App\Http\Middleware;

use Closure;
use Illuminate\Http\Request;

class German
{
    public function handle(Request $request, Closure $next)
    {
        app()->setLocale('de');

        return $next($request);
    }
}
