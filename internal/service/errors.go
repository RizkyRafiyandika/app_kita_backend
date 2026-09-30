package service

import "errors"

// ErrValidation menandai error input klien (handler memetakannya ke 400). Dipakai semua service;
// error yang khusus satu fitur didefinisikan di file service fitur itu.
var ErrValidation = errors.New("input tidak valid")
