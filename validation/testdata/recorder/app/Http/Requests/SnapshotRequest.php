<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class SnapshotRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'picture' => ['nullable', 'image', 'mimes:jpeg,png,jpg,gif', 'max:2', 'dimensions:max_width=64,max_height=64'],
            'frame' => ['nullable', 'dimensions:max_width=64,width,max_width=8'],
            'icon' => ['nullable', 'image'],
            'cover' => ['nullable', 'mimes:png'],
        ];
    }
}
