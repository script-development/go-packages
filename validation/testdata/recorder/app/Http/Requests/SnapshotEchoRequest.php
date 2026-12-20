<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class SnapshotEchoRequest extends FormRequest
{
    public function rules(): array
    {
        return ['picture' => ['nullable']];
    }
}
