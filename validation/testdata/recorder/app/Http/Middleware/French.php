<?php

namespace App\Http\Middleware;

use Closure;
use Illuminate\Http\Request;

class French
{
    public function handle(Request $request, Closure $next)
    {
        app()->setLocale('fr');

        return $next($request);
    }
}
