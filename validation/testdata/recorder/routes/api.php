<?php

use App\Http\Requests\CrateRequest;
use App\Http\Requests\EntryRequest;
use App\Http\Requests\RoundRequest;
use Illuminate\Support\Facades\Route;

Route::post('/entries', fn (EntryRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/crates/{crate}', fn (CrateRequest $request) => response()->json(['valid' => $request->validated()]));
Route::post('/rounds', fn (RoundRequest $request) => response()->json(['valid' => $request->validated()]));
