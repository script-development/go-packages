<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class StampRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'code' => ['required', 'uuid'],
            'ref' => ['nullable', 'uuid'],
            'day' => ['sometimes', 'date_format:Y-m-d'],
            'count' => ['sometimes', 'integer', 'numeric'],
            'tally' => ['sometimes', 'numeric', 'integer'],
            'level' => ['sometimes', 'integer', 'between:1,7'],
            'ratio' => ['sometimes', 'numeric', 'between:0.5,2.5'],
            'shift' => ['sometimes', 'numeric', 'between:-1,1'],
            'label' => ['sometimes', 'string', 'between:2,4'],
            'marks' => ['sometimes', 'array', 'between:1,3'],
            'marks.*.day' => ['required', 'date_format:Y-m-d'],
        ];
    }
}
