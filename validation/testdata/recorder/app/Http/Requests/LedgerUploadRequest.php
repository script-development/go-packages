<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class LedgerUploadRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'receipt' => ['nullable', 'max:3072'],
            'scan' => ['nullable', 'max:2048'],
        ];
    }
}
