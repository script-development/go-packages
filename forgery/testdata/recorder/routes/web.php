<?php

use Illuminate\Support\Facades\Route;

Route::get('/token', fn () => response()->json(['token' => csrf_token()]));
Route::match(['GET', 'HEAD', 'OPTIONS', 'POST', 'PUT', 'PATCH', 'DELETE'], '/write', fn () => response()->json(['passed' => true]));
