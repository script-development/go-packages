<?php

namespace App\Http\Middleware;

use Closure;
use Illuminate\Http\Request;
use Illuminate\Support\Facades\DB;

class LedgerTables
{
    public function handle(Request $request, Closure $next)
    {
        config(['database.default' => 'ledger', 'database.connections.ledger' => ['driver' => 'sqlite', 'database' => ':memory:', 'prefix' => '']]);
        DB::statement('create table ledger_accounts (id integer primary key)');
        DB::statement('create table ledger_members (id integer primary key, email text)');
        DB::table('ledger_accounts')->insert([['id' => 1], ['id' => 2], ['id' => 3]]);
        DB::table('ledger_members')->insert([['id' => 1, 'email' => 'one@example.test'], ['id' => 2, 'email' => 'two@example.test']]);

        return $next($request);
    }
}
