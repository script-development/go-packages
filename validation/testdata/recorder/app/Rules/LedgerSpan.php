<?php

namespace App\Rules;

use Closure;
use Illuminate\Contracts\Validation\DataAwareRule;
use Illuminate\Contracts\Validation\ValidationRule;
use Illuminate\Support\Arr;
use Illuminate\Support\Str;

class LedgerSpan implements DataAwareRule, ValidationRule
{
    private array $data = [];

    public function setData(array $data): static
    {
        $this->data = $data;

        return $this;
    }

    public function validate(string $attribute, mixed $value, Closure $fail): void
    {
        $opened = Arr::get($this->data, Str::beforeLast($attribute, '.').'.opened');
        if (! is_int($value) || ! is_int($opened) || $value < $opened) {
            $fail('validation.ledger_span')->translate();
        }
    }
}
