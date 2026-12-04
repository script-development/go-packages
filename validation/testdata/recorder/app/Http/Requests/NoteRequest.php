<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class NoteRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'title' => ['required', 'string', 'max:40'],
            'flag' => ['required', 'string', 'in:0,1,'],
            'memo' => ['nullable', 'string', 'min:3'],
        ];
    }
}
