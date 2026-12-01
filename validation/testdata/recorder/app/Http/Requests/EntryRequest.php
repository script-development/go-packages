<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class EntryRequest extends FormRequest
{
    public function rules(): array
    {
        $base = [
            'kind' => ['required', 'in:sample,probe'],
            'group' => ['required', 'string', 'max:64'],
            'bay' => ['nullable', 'string', 'max:64'],
        ];

        return match ($this->input('kind')) {
            'sample' => [
                ...$base,
                'weight' => ['required', 'integer', 'min:1', 'max:5000'],
                'readings' => ['required', 'array', 'min:1'],
                'readings.*.label' => ['required', 'string', 'max:128'],
                'readings.*.value' => ['required', 'numeric'],
            ],
            'probe' => [
                ...$base,
                'weight' => ['sometimes', 'integer', 'min:0', 'max:5000'],
                'readings' => ['sometimes', 'array'],
                'mark' => ['required', 'array'],
                'mark.code' => ['required', 'string', 'max:128'],
                'mark.level' => ['required', 'numeric'],
            ],
            default => $base,
        };
    }
}
