<?php

namespace App\Rules\Ledger;

use Closure;
use Illuminate\Contracts\Validation\ValidationRule;

class Exists implements ValidationRule
{
    public function validate(string $attribute, mixed $value, Closure $fail): void
    {
        $fail('validation.exists')->translate();
    }
}
