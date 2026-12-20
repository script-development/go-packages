<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class StampPickRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'slots' => ['sometimes', 'array'],
            'slots.*.pick' => ['sometimes', 'integer', 'in_array:pool.*.code_id'],
            'pool' => ['sometimes', 'array'],
            'pool.*.code_id' => ['integer'],
        ];
    }
}
