<?php

use App\Http\Requests;
use App\Http\Requests\AccountRequest;
use App\Http\Requests\CrateRequest;
use App\Http\Requests\EntryRequest;
use App\Http\Requests\FlagRequest;
use App\Http\Requests\RoundRequest;
use Illuminate\Http\Request;
use Illuminate\Support\Facades\Route;

Route::post('/entries', fn (EntryRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/crates/{crate}', fn (CrateRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/rounds', fn (RoundRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/flags', fn (FlagRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/accounts', fn (AccountRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/remarks', fn (Requests\RemarkRequest $request) => response()->json(['valid' => $request->validated()]));

Route::post('/plain/entries', fn (Requests\PlainEntryRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/plain/rounds', fn (Requests\PlainRoundRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/known/entries', fn (Requests\KnownEntryRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/known/crates/{crate}', fn (Requests\KnownCrateRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/known/rounds', fn (Requests\KnownRoundRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/known/accounts', fn (Requests\KnownAccountRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/never-trim', fn (Requests\NeverTrimRequest $request) => response()->json(['valid' => $request->validated()]));

Route::post('/tallies', fn (Requests\TallyRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/first/tallies', fn (Requests\FirstTallyRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/first/plain/tallies', fn (Requests\FirstPlainTallyRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/first/known/tallies', fn (Requests\FirstKnownTallyRequest $request) => response()->json(['valid' => $request->validated()]));

Route::post('/rules', fn (Requests\RuleRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/first/rules', fn (Requests\FirstRuleRequest $request) => response()->json(['valid' => $request->validated()]));

Route::post('/snapshots', fn (Requests\SnapshotRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/snapshots/echo', function (Requests\SnapshotEchoRequest $request) {
    $file = $request->validated()['picture'] ?? null;
    if (! $file instanceof Illuminate\Http\UploadedFile) {
        return response()->json(['file' => null]);
    }

    return response()->json(['file' => [
        'name' => bin2hex($file->getClientOriginalName()),
        'uploaded' => $file->isValid(),
        'size' => $file->isValid() ? $file->getSize() : null,
        'sha256' => $file->isValid() ? hash_file('sha256', $file->getRealPath()) : null,
    ]]);
});

Route::post('/ledger/uploads', function (Requests\LedgerUploadRequest $request) {
    $file = $request->validated()['receipt'] ?? null;
    if (! $file instanceof Illuminate\Http\UploadedFile) {
        return response()->json(['file' => null]);
    }

    return response()->json(['file' => [
        'name' => bin2hex($file->getClientOriginalName()),
        'uploaded' => $file->isValid(),
        'size' => $file->isValid() ? $file->getSize() : null,
        'sha256' => $file->isValid() ? hash_file('sha256', $file->getRealPath()) : null,
    ]]);
});

Route::prefix('fr')->middleware(App\Http\Middleware\French::class)->group(function () {
    Route::post('/rules', fn (Requests\RuleRequest $request) => response()->json(['valid' => $request->validated()]));
    Route::post('/snapshots', fn (Requests\SnapshotRequest $request) => response()->json(['valid' => $request->validated()]));
});

Route::prefix('de')->middleware(App\Http\Middleware\German::class)->group(function () {
    Route::post('/parcels', fn (Requests\ParcelRequest $request) => response()->json(['valid' => $request->validated()]));
    Route::post('/plain/parcels', fn (Requests\PlainParcelRequest $request) => response()->json(['valid' => $request->validated()]));
    Route::post('/known/parcels', fn (Requests\KnownParcelRequest $request) => response()->json(['valid' => $request->validated()]));
    Route::post('/remarks', fn (Requests\RemarkRequest $request) => response()->json(['valid' => $request->validated()]));
});

Route::match(['get', 'put', 'patch', 'delete', 'options', 'query'], '/entries', fn (EntryRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/notes', fn (Requests\NoteRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/emails', fn (Requests\EmailRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/stamps', fn (Requests\StampRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/stamp-sets', fn (Requests\StampSetRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/stamp-sets-named', fn (Requests\StampSetNamedRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/stamp-picks', fn (Requests\StampPickRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/recast', fn (Requests\RecastRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/hex/entries', function (EntryRequest $request) {
    $valid = $request->validated();
    array_walk_recursive($valid, function (&$value) {
        $value = is_string($value) ? bin2hex($value) : $value;
    });

    return response()->json(['valid' => $valid]);
});

Route::match(['get', 'post', 'put'], '/input/{name}', function (Request $request, string $name) {
    $input = $request->input($name);

    return response()->json(['type' => get_debug_type($input), 'hex' => is_array($input) ? null : bin2hex((string) $input)]);
});

Route::post('/trimform/hex', function (Requests\TrimFormRequest $request) {
    $bytes = function (array $a) use (&$bytes): int {
        $n = 0;
        foreach ($a as $key => $value) {
            $n += strlen((string) $key) + (is_array($value) ? $bytes($value) : (is_string($value) ? strlen($value) : 0));
        }

        return $n;
    };
    $valid = $request->validated();
    abort_if($bytes($valid) > 1024, 413);

    $hex = function (array $a) use (&$hex): array {
        $out = [];
        foreach ($a as $key => $value) {
            $out[bin2hex((string) $key)] = is_array($value) ? $hex($value) : (is_string($value) ? bin2hex($value) : $value);
        }

        return $out;
    };

    return response()->json(['valid' => $hex($valid)]);
});

Route::post('/ledger/distinct', fn (Requests\LedgerDistinctRequest $request) => response()->json(['valid' => $request->validated()]))
    ->middleware(App\Http\Middleware\LedgerLocale::class);
Route::post('/ledger/keys', function (Requests\LedgerKeysRequest $request) {
    $names = $request->validated()['names'];

    return response()->json([
        'valid' => $request->validated(),
        'keys' => array_map('strval', array_keys($names)),
        'list' => array_is_list($names),
    ]);
});

Route::middleware(App\Http\Middleware\LedgerTables::class)->group(function () {
    Route::post('/ledger', fn (Requests\LedgerRequest $request) => response()->json(['valid' => $request->validated()]));
    Route::post('/ledger/object', fn (Requests\LedgerObjectRequest $request) => response()->json(['valid' => $request->validated()]));
    Route::post('/ledger/caps', fn (Requests\LedgerCapRequest $request) => response()->json(['valid' => $request->validated()]));
    Route::post('/ledger/members/{member}', fn (Requests\LedgerMemberRequest $request) => response()->json(['valid' => $request->validated()]));
    Route::post('/ledger/ids', fn (Requests\LedgerIdsRequest $request) => response()->json(['valid' => $request->validated()]));
    Route::post('/ledger/only', fn (Requests\LedgerOnlyRequest $request) => response()->json(['valid' => $request->validated()]));
    Route::post('/ledger/catalog', fn (Requests\LedgerRequest $request) => response()->json(['valid' => $request->validated()]))
        ->middleware(App\Http\Middleware\LedgerLocale::class);
});
Route::post('/roster', fn (Requests\RosterRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/plain/roster', fn (Requests\PlainRosterRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/known/roster', fn (Requests\KnownRosterRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/roster-teams', fn (Requests\RosterTeamRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/known/roster-teams', fn (Requests\KnownRosterTeamRequest $request) => response()->json(['valid' => $request->validated()]));
