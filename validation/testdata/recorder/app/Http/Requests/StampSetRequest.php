<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class StampSetRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'slots' => ['sometimes', 'array'],
            'slots.*.id' => ['integer', 'distinct'],
            'slots.*.tag' => ['sometimes', 'string', 'distinct'],
            'slots.*.pick' => ['sometimes', 'integer', 'in_array:pool.*.code_id'],
            'slots.*.subs' => ['sometimes', 'array'],
            'slots.*.subs.*.code' => ['integer', 'distinct'],
            'pool' => ['sometimes', 'array'],
            'pool.*.code_id' => ['integer'],
            'marks' => ['sometimes', 'array'],
            'marks.*' => ['integer', 'distinct'],
            'keeps' => ['sometimes', 'array'],
            'keeps.*' => ['integer', 'in_array:marks.*'],
        ];
    }
}
