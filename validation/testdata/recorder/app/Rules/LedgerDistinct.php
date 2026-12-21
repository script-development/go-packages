<?php

namespace App\Rules;

use Closure;
use Illuminate\Contracts\Validation\ValidationRule;

class LedgerDistinct implements ValidationRule
{
    public function validate(string $attribute, mixed $value, Closure $fail): void
    {
        if (! is_array($value)) {
            return;
        }
        $dates = array_column($value, 'date');
        if (count($dates) !== count(array_unique($dates))) {
            $fail('validation.ledger_distinct')->translate();
        }
    }
}
