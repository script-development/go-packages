<?php

namespace App\Http\Middleware;

use Closure;
use Illuminate\Http\Request;

class LedgerLocale
{
    public function handle(Request $request, Closure $next)
    {
        app()->setLocale('ledger');

        return $next($request);
    }
}
