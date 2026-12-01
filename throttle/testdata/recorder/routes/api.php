<?php

use Illuminate\Support\Facades\Route;

Route::get('/small', fn () => response()->json(['route' => 'small']))->middleware('throttle:10,1');
Route::get('/large', fn () => response()->json(['route' => 'large']))->middleware('throttle:60,1');
Route::get('/one', fn () => response()->json(['route' => 'one']))->middleware('throttle:1,1');
Route::get('/refused', fn () => abort(422, 'Refused by the handler.'))->middleware('throttle:10,1');
Route::get('/throttle-then-auth', fn () => response()->json(['route' => 'throttle-then-auth']))->middleware(['throttle:3,1', 'auth']);
Route::get('/auth-then-throttle', fn () => response()->json(['route' => 'auth-then-throttle']))->middleware(['auth', 'throttle:3,1']);
