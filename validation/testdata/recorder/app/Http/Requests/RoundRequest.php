<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class RoundRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'owner_id' => ['required', 'integer', 'min:1'],
            'round' => ['required', 'integer', 'min:1'],
            'round_label' => ['required', 'string', 'max:128'],
            'opened_at' => ['required', 'date'],
            'closed_at' => ['required', 'date', 'after:opened_at'],
        ];
    }
}
